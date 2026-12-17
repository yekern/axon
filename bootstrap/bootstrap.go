// Package bootstrap assembles the composition root: config → logger →
// providers → router (core-architecture §3). It also owns the generic
// shutdown-hook and readiness-probe registries used by the serve command.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yekern/axon"
	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/captcha"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/cookie"
	"github.com/yekern/axon/cron"
	"github.com/yekern/axon/crypt"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/event"
	"github.com/yekern/axon/filesystem"
	"github.com/yekern/axon/httpclient"
	"github.com/yekern/axon/i18n"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/notification"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/redis"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/sms"
	"github.com/yekern/axon/support"
	"github.com/yekern/axon/tracing"
	"github.com/yekern/axon/validate"
	"github.com/yekern/axon/view"
	"github.com/yekern/axon/vite"
	"github.com/yekern/axon/websocket"
)

var (
	hooksMu    sync.Mutex
	closeHooks []func()

	probesMu sync.Mutex
	probes   = map[string]func() error{}
)

// OnClose registers a shutdown hook, run in reverse order at shutdown.
func OnClose(fn func()) {
	hooksMu.Lock()
	defer hooksMu.Unlock()
	closeHooks = append(closeHooks, fn)
}

// RegisterProbe registers a readiness probe by name.
func RegisterProbe(name string, fn func() error) {
	probesMu.Lock()
	defer probesMu.Unlock()
	probes[name] = fn
}

// RunCloseHooks executes close hooks in reverse registration order. Hooks are
// consumed, so repeated calls (e.g. serve cleanup + command teardown) are no-ops.
func RunCloseHooks() {
	hooksMu.Lock()
	hooks := closeHooks
	closeHooks = nil
	hooksMu.Unlock()
	for i := len(hooks) - 1; i >= 0; i-- {
		hooks[i]()
	}
}

// shutdownBooted tears down a booted app for non-serve commands: close hooks
// are consumed (idempotent) and the logger is flushed.
func shutdownBooted() {
	RunCloseHooks()
	logger.Sync()
}

// RunProbes runs every readiness probe, returning failures keyed by name.
func RunProbes() map[string]error {
	probesMu.Lock()
	ps := make(map[string]func() error, len(probes))
	for k, v := range probes {
		ps[k] = v
	}
	probesMu.Unlock()
	failures := map[string]error{}
	for name, fn := range ps {
		if err := fn(); err != nil {
			failures[name] = err
		}
	}
	return failures
}

func reset() {
	hooksMu.Lock()
	closeHooks = nil
	hooksMu.Unlock()
	probesMu.Lock()
	probes = map[string]func() error{}
	probesMu.Unlock()
}

// Bootstrap builds the composition root (core §3): load config → logger →
// init logger → register providers → boot providers → assemble the router →
// validate. On any failure after resources are opened, it tears down whatever
// was started (close hooks + logger.Sync) so a failed boot never leaks pools,
// goroutines, or file handles.
func Bootstrap(opts Options) (*axon.Application, error) {
	reset()
	app := axon.NewApplication(opts.Name, opts.Version)

	// Step 2: configuration.
	cfg, err := config.Load(opts.ConfigPath)
	if err != nil {
		return nil, err
	}
	// Apply the preset for the loaded env first, then let Configure run and
	// only mark format/output explicit when Configure actually changed them
	// (a callback that only tweaks storage must not disable production's
	// json/file preset).
	cfg.ApplyProductionLogPreset()
	if opts.Configure != nil {
		beforeFormat, beforeOutput := cfg.Log.Format, cfg.Log.Output
		if err := opts.Configure(cfg); err != nil {
			return nil, fmt.Errorf("bootstrap: configure: %w", err)
		}
		cfg.MarkLogExplicit(cfg.Log.Format != beforeFormat, cfg.Log.Output != beforeOutput)
	}
	// Re-apply the preset against the final app.env (Configure may change it).
	cfg.ApplyProductionLogPreset()
	app.SetConfig(cfg)
	app.SetEnv(cfg.App.Env)
	if err := applyEnv(cfg); err != nil {
		return nil, err
	}
	// Config-only safety checks run before any resource is opened (fail fast).
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}

	// Step 3: unified logger.
	if err := logger.Init(cfg.Log); err != nil {
		return nil, err
	}
	logger.RedirectGin() // gin DefaultWriter/ErrorWriter share the zap sink (logger.md §2)
	app.SetLogger(logger.L())
	database.SetIDStrategy(cfg.App.IDStrategy)
	database.SetEnv(cfg.App.Env)
	if err := database.SetNodeID(cfg.App.SnowflakeNode); err != nil {
		return nil, fmt.Errorf("bootstrap: %w", err)
	}

	// Defer teardown from here on: any later failure (router, assembly, provider)
	// runs the close hooks that assemble already registered and flushes logs.
	success := false
	defer func() {
		if !success {
			crypt.SetDefault(nil)
			RunCloseHooks()
			logger.Sync()
		}
	}()

	// Tracing provider (OTLP when enabled; no-op otherwise). Registered before
	// router/assembly so the gin middleware and hooks see the active provider;
	// the shutdown hook runs last (close hooks are LIFO).
	tcfg := cfg.Tracing
	if tcfg.ServiceName == "" {
		tcfg.ServiceName = cfg.App.Name
	}
	shutdownTracing, err := tracing.Init(tcfg)
	if err != nil {
		return nil, fmt.Errorf("bootstrap: %w", err)
	}
	OnClose(shutdownTracing)

	// Create the router (fixed middleware) before business providers mount
	// routes (core-architecture §3 step 6).
	if err := createRouter(app); err != nil {
		return nil, err
	}

	// Step 4: assemble the built-in singletons in dependency order — flat
	// construction, no service container. Each resource registers its close
	// hook as it is created, so a mid-assembly failure tears down what opened.
	if err := assemble(app, cfg, opts); err != nil {
		return nil, err
	}

	// Readiness probes (close hooks are registered inside assemble).
	registerProbes(app)

	// Step 5: business providers mount routes and override defaults.
	for i, p := range opts.Providers {
		if err := p(app); err != nil {
			return nil, fmt.Errorf("bootstrap: provider %d: %w", i, err)
		}
	}

	// Tracing hooks run after providers so provider-built/overridden abilities
	// are instrumented too; hooks are no-ops when tracing is disabled.
	if tracing.Enabled() {
		if m := app.Database(); m != nil {
			for _, name := range m.Names() {
				tracing.OnGorm(m.DB(name))
			}
		}
		if q := app.Queue(); q != nil {
			if wrapped := tracing.OnQueue(q); wrapped != q {
				app.SetQueue(wrapped)
			}
		}
		if hc := app.HTTPClient(); hc != nil {
			tracing.OnHTTPClient(hc.HTTPClient())
		}
	}

	// Step 6: finalize the router (auth factories, websocket hub, rate limit,
	// health routes) now that business providers have run.
	if err := finalizeRouter(app); err != nil {
		return nil, err
	}
	if err := validateRoutes(app); err != nil {
		return nil, err
	}

	success = true
	return app, nil
}

// applyEnv sets the process timezone, gin trusted proxies, and gin mode.
func applyEnv(cfg *config.Config) error {
	if cfg.App.Timezone != "" {
		loc, err := time.LoadLocation(cfg.App.Timezone)
		if err != nil {
			return fmt.Errorf("bootstrap: invalid app.timezone %q: %w", cfg.App.Timezone, err)
		}
		time.Local = loc
	}
	if cfg.App.Env == "production" {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}
	return nil
}

// registerProbes wires the DB/Redis readiness probes. Close hooks are
// registered inside assemble, one per resource as it is created.
func registerProbes(app *axon.Application) {
	RegisterProbe("database", func() error {
		db := app.DB()
		if db == nil {
			return errors.New("database unavailable")
		}
		sqlDB, err := db.DB()
		if err != nil {
			return err
		}
		return sqlDB.PingContext(context.Background())
	})
	RegisterProbe("redis", func() error {
		rc := app.Redis()
		if rc == nil {
			return errors.New("redis unavailable")
		}
		return rc.Ping(context.Background()).Err()
	})
	RegisterProbe("cron", func() error {
		s := app.Cron()
		if s == nil {
			return nil
		}
		if cfg := app.Config(); cfg != nil && !cfg.Cron.Enabled {
			return nil
		}
		if !s.Running() {
			return errors.New("cron scheduler not running")
		}
		return nil
	})
	RegisterProbe("queue", func() error {
		q := app.Queue()
		if q == nil {
			return errors.New("queue unavailable")
		}
		if p, ok := q.(queue.Prober); ok {
			return p.Probe(context.Background())
		}
		return nil
	})
}

// createRouter builds the router (fixed middleware) before business providers
// mount routes (core-architecture §3 step 4).
func createRouter(app *axon.Application) error {
	cfg := app.Config()
	r := router.NewRouter(cfg.App.URL)
	r.SetMaxBodyBytes(cfg.Server.MaxBodyBytes)
	if err := r.SetTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		return fmt.Errorf("bootstrap: invalid server.trusted_proxies: %w", err)
	}
	// Fixed framework middleware (middleware.md §1), registered before provider
	// assembly so business middleware registered later runs after them. AccessLog
	// is outermost so it observes the final status even after Recovery writes 5xx.
	r.Use(middleware.AccessLog())
	r.Use(middleware.Recovery())
	r.Use(middleware.RequestID())
	if cfg.Tracing.Enabled {
		r.Use(middleware.Tracing())
	}
	r.Use(middleware.CORS(cfg.Cors))
	r.Use(middleware.BodyLimit(cfg.Server.MaxBodyBytes))
	r.Use(middleware.Lang(cfg.I18n.Default))
	app.SetRouter(r)
	return nil
}

// assemble constructs the built-in singletons in dependency order (database →
// redis → cache → jwt/authorizer → filesystem) and stores them on the app —
// flat assembly, no service container, no Register/Boot two-phase.
func assemble(app *axon.Application, cfg *config.Config, opts Options) error {
	ctx := context.Background()

	// cipher (app.key): the one required key. Missing → fail startup, no
	// half-boot (crypt.md §2).
	if cfg.App.Key == "" {
		return errors.New("bootstrap: app.key is required (run key:generate, or set AXON_APP_KEY)")
	}
	cipher, err := crypt.NewCipher(cfg.App.Key)
	if err != nil {
		return fmt.Errorf("bootstrap: crypt: %w", err)
	}
	crypt.SetDefault(cipher)
	app.SetCipher(cipher)
	app.SetCookie(cookie.New(cfg.Cookie, cipher))

	// log.gorm_level is the default for connections that do not set their own.
	if cfg.Log.GormLevel != "" {
		for name, conn := range cfg.Database.Connections {
			if conn.LogLevel == "" {
				conn.LogLevel = cfg.Log.GormLevel
				cfg.Database.Connections[name] = conn
			}
		}
	}
	db, err := database.NewManager(cfg.Database, cfg.Log.SlowSQL)
	if err != nil {
		return fmt.Errorf("bootstrap: database: %w", err)
	}
	// Register the close hook before Validate so a validation failure still
	// closes any connection pools it opened. Hooks resolve the live app
	// getters so provider overrides are closed too.
	OnClose(func() {
		if m := app.Database(); m != nil {
			_ = m.Close()
		}
	})
	if err := db.Validate(ctx); err != nil {
		return err
	}
	app.SetDatabase(db)

	rc := redis.New(cfg.Redis)
	// Register before Ping so a ping failure still closes the client pools.
	OnClose(func() {
		if c := app.Redis(); c != nil {
			_ = c.Close()
		}
	})
	if err := rc.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("bootstrap: redis: %w", err)
	}
	app.SetRedis(rc)

	// Only construct the default cache when no override is supplied, so an
	// override does not open (and then leak) a discarded backend.
	var c cache.CacheInterface
	if opts.Cache != nil {
		c = opts.Cache
	} else {
		var err error
		c, err = cache.NewWithDeps(cfg.Cache, cache.Deps{Redis: rc, DB: app.DB(), Env: cfg.App.Env}, opts.CacheDrivers...)
		if err != nil {
			return fmt.Errorf("bootstrap: cache: %w", err)
		}
	}
	app.SetCache(c)
	OnClose(func() {
		switch cl := app.Cache().(type) {
		case nil:
		case interface{ Close() }:
			cl.Close()
		case interface{ Close() error }:
			_ = cl.Close()
		}
	})
	if cfg.App.Env == "production" {
		if _, ok := c.(cache.DistributedLockStore); !ok {
			app.Logger().Warn("cache backend is process-local; session/captcha/permissions/rate-limit are not shared across instances",
				zap.String("cache.driver", cfg.Cache.Driver))
		}
	}

	j, err := auth.NewGuardRegistry(cfg.JWT, c)
	if err != nil {
		return fmt.Errorf("bootstrap: jwt: %w", err)
	}
	app.SetJWT(j)

	var authorizer auth.Authorizer = auth.NewRBACAuthorizer(c, nil, 0, 5*time.Minute)
	if opts.Authorizer != nil {
		authorizer = opts.Authorizer
	}
	app.SetAuthorizer(authorizer)

	if err := filesystem.CheckProduction(cfg.Storage, cfg.App.Env); err != nil {
		return err
	}
	fs, err := filesystem.New(cfg.Storage, cfg.App.URL, opts.FilesystemDrivers...)
	if err != nil {
		return fmt.Errorf("bootstrap: filesystem: %w", err)
	}
	app.SetFilesystem(fs)

	// outbound HTTP client (timeouts/retries/pool/TLS; tracing transport is
	// attached after providers via OnHTTPClient).
	hc := httpclient.New(cfg.HttpClient, app.Logger())
	app.SetHTTPClient(hc)
	// Resolve the client at shutdown so a provider overriding it via
	// SetHTTPClient also gets its idle connections closed.
	OnClose(func() {
		if client := app.HTTPClient(); client != nil {
			client.CloseIdleConnections()
		}
	})

	// queue (reuses the redis client; T14 adds rocketmq/rabbitmq/nsq drivers).
	if err := queue.CheckProduction(cfg.Queue, cfg.App.Env); err != nil {
		return fmt.Errorf("bootstrap: queue: %w", err)
	}
	q, err := queue.NewWithDeps(cfg.Queue, queue.Deps{Redis: rc, DB: app.DB(), Env: cfg.App.Env}, opts.QueueDrivers...)
	if err != nil {
		return fmt.Errorf("bootstrap: queue: %w", err)
	}
	// Wrap before event/notification consume the queue so those paths are
	// traced too (no-op unchanged when tracing is disabled).
	q = tracing.OnQueue(q)
	app.SetQueue(q)
	OnClose(func() {
		if q := app.Queue(); q != nil {
			_ = q.Close()
		}
	})

	// event dispatcher (bridged to <app>.events via the queue).
	dispatcher := opts.EventDispatcher
	if dispatcher == nil {
		dispatcher = event.NewDispatcher(event.WithQueue(q, cfg.App.Name+".events"))
	}
	app.SetEventDispatcher(dispatcher)
	OnClose(func() {
		if d := app.EventDispatcher(); d != nil {
			d.Close()
		}
	})

	// i18n (locale files; missing/malformed → startup failure).
	m, err := i18n.New(cfg.I18n)
	if err != nil {
		return fmt.Errorf("bootstrap: i18n: %w", err)
	}
	app.SetI18n(m)

	// validator (struct-tag validation with i18n-backed messages).
	app.SetValidator(validate.New(m))

	// captcha (image mode; answers live in the configured cache backend).
	captchaSvc, err := captcha.New(cfg.Captcha, c)
	if err != nil {
		return fmt.Errorf("bootstrap: captcha: %w", err)
	}
	app.SetCaptcha(captchaSvc)

	// sms (log driver for local development; cloud vendors are injected via
	// Options.SmsDrivers in T21).
	smsSender, err := sms.New(&cfg.Sms, opts.SmsDrivers...)
	if err != nil {
		return fmt.Errorf("bootstrap: sms: %w", err)
	}
	app.SetSMS(smsSender)

	// mail (log driver for local development; smtp and cloud vendors are
	// injected via Options.MailDrivers).
	mailer, err := mail.New(&cfg.Mail, opts.MailDrivers...)
	if err != nil {
		return fmt.Errorf("bootstrap: mail: %w", err)
	}
	app.SetMailer(mailer)

	// session (server-side, values stored in the configured cache backend).
	sessionMgr := session.New(c, cfg.Session)
	app.SetSession(sessionMgr)
	if r := app.Router(); r != nil {
		// Fixed middleware order (middleware.md §1): Session (#7) before CSRF (#8);
		// MethodOverride (#9) rewrites _method before gin matches the route.
		r.UseBeforeRouting(middleware.MethodOverride())
		r.Use(middleware.Session(sessionMgr))
		r.Use(middleware.CSRF(cfg.Csrf))
	}

	// view renderer (server-side html/template; optional when the directory
	// does not exist, e.g. API-only apps). Bootstrap injects the request-bound
	// template context through Context.Render.
	if cfg.View.Dir != "" {
		if _, err := os.Stat(cfg.View.Dir); err == nil {
			var viewFuncs htmltemplate.FuncMap
			if cfg.Vite.Enabled {
				viewFuncs = view.ViteFuncs(vite.New(cfg.Vite))
			}
			renderer, err := view.New(cfg.View.Dir, viewFuncs)
			if err != nil {
				return fmt.Errorf("bootstrap: view: %w", err)
			}
			app.SetView(renderer)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("bootstrap: view dir: %w", err)
		}
	}

	// cron scheduler (started by the serve command; lock uses the cache
	// backend). Stays constructible when disabled so providers can register
	// jobs regardless of the enabled flag.
	if cfg.Cron.Enabled && cfg.Cron.LockTTL > 0 {
		if _, ok := c.(cache.DistributedLockStore); !ok {
			if cfg.App.Env == "production" {
				return errors.New("bootstrap: cron distributed lock requires a multi-instance cache backend (redis or database) in production")
			}
			app.Logger().Warn("cron: distributed lock requires a multi-instance cache backend (redis or database); memory/ristretto is single-instance only",
				zap.String("cache.driver", cfg.Cache.Driver))
		}
	}
	scheduler := cron.New(cfg.Cron, app.Logger(), c)
	app.SetCron(scheduler)
	OnClose(func() {
		if s := app.Cron(); s != nil {
			s.Stop()
		}
	})

	// websocket hub (redis bus when enabled and available).
	var bus websocket.Bus
	if cfg.WS.BusEnabled && app.Redis() != nil {
		bus = websocket.NewRedisBus(app.Redis(), "ws:bus")
	}
	wsMgr := websocket.NewManager(cfg.WS, bus)
	app.SetWebSocket(wsMgr)
	OnClose(func() {
		if m := app.WebSocket(); m != nil {
			m.Close()
		}
	})

	// notification orchestrator (mail/sms/websocket + queue for async).
	app.SetNotifier(notification.New(app.Mailer(), app.SMS(), wsMgr, app.Queue()))

	return nil
}

// finalizeRouter applies auth factories, the websocket hub, rate limiting, and
// health routes after business providers have run.
func finalizeRouter(app *axon.Application) error {
	cfg := app.Config()
	r := app.Router()

	if app.JWT() != nil {
		authz := app.Authorizer()
		r.SetAuthFactories(
			func(mode router.AuthMode, guard string) router.MiddlewareFunc {
				switch mode {
				case router.AuthRequired:
					return middleware.AuthRequired(app.JWT(), guard)
				case router.AuthOptional:
					return middleware.AuthOptional(app.JWT(), guard)
				default:
					return nil
				}
			},
			func(perms []string) router.MiddlewareFunc {
				return middleware.Require(authz, perms)
			},
		)
	}

	// Rate limiting (T27): ip-keyed runs in the global slot (before auth, so it
	// also throttles anonymous floods); user-keyed must run after auth to see the
	// identity, so it goes in the post-auth slot.
	if cfg.RateLimit.Enabled {
		rl, err := middleware.RateLimit(cfg.RateLimit, app.Redis())
		if err != nil {
			return fmt.Errorf("bootstrap: rate limit: %w", err)
		}
		if cfg.RateLimit.KeyBy == "user" || cfg.RateLimit.KeyBy == "ip+user" {
			r.SetPostAuth(rl)
		} else {
			r.Use(rl)
		}
	}

	// websocket hub (created in assemble; wired here for Upgrade routes).
	r.SetWebSocket(app.WebSocket())

	// Localization manager for Context.T and Fail MsgID lookup.
	r.SetI18n(app.I18n())
	// Struct validator for Context.BindAndValidate.
	r.SetValidator(app.Validator())

	// Per-request service injection (core-architecture §4.1): bootstrap provides
	// the injector that stores resolved singletons into the request KV.
	r.SetServices(func(c *router.Context) {
		c.Set("db", app.DB())
		c.Set("cache", app.Cache())
		c.Set("redis", app.Redis())
		c.Set("logger", app.Logger())
		c.Set("config", app.Config())
		c.Set(string(support.AuthorizerKey), app.Authorizer())
		c.Set(string(support.CookieKey), app.Cookie())
		c.Set("view", app.View())
	})

	registerHealthRoutes(r)
	return nil
}

func registerHealthRoutes(r *router.Router) {
	// Raw routes: probes bypass session/CSRF/rate limiting/access logging so
	// they are side-effect-free and never throttled (kubelet probes from one
	// node IP can otherwise exhaust the global rate limit).
	r.GET("/healthz", func(c *router.Context) {
		c.Status(200)
	}).Raw()
	r.GET("/readyz", func(c *router.Context) {
		if failures := RunProbes(); len(failures) > 0 {
			details := make(map[string]string, len(failures))
			for name, err := range failures {
				details[name] = err.Error()
			}
			c.JSON(503, gin.H{"status": "unready", "checks": details})
			return
		}
		c.Status(200)
	}).Raw()
}

// validateConfig runs config-only startup safety checks before any resource is
// opened. Production-only checks that depend on abilities not yet implemented
// (crypt/sms/mail — T16/T20/T22) are added alongside those tasks.
func validateConfig(cfg *config.Config) error {
	switch cfg.App.Env {
	case "local", "dev", "production":
	default:
		return fmt.Errorf("bootstrap: invalid app.env %q (want local|dev|production)", cfg.App.Env)
	}
	if cfg.App.SnowflakeNode < 0 || cfg.App.SnowflakeNode > 1023 {
		return fmt.Errorf("bootstrap: invalid app.snowflake_node %d (want 0..1023)", cfg.App.SnowflakeNode)
	}
	for _, o := range cfg.Cors.AllowedOrigins {
		if o == "*" && cfg.Cors.AllowCredentials {
			return errors.New("bootstrap: cors.allowed_origins '*' cannot be combined with allow_credentials=true")
		}
	}
	if cfg.App.Env == "production" && cfg.App.Key == "" {
		return errors.New("bootstrap: app.key is required in production")
	}
	if cfg.Cron.Timezone != "" {
		if _, err := time.LoadLocation(cfg.Cron.Timezone); err != nil {
			return fmt.Errorf("bootstrap: invalid cron.timezone %q: %w", cfg.Cron.Timezone, err)
		}
	}
	if err := sms.CheckProduction(&cfg.Sms, cfg.App.Env); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	if err := mail.CheckProduction(&cfg.Mail, cfg.App.Env); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Session.SameSite)) {
	case "", "lax", "strict":
	case "none":
		if !cfg.Session.Secure {
			return errors.New("bootstrap: session.same_site=none requires session.secure=true")
		}
	default:
		return fmt.Errorf("bootstrap: invalid session.same_site %q", cfg.Session.SameSite)
	}
	if cfg.Cookie.MaxAge < 0 {
		return fmt.Errorf("bootstrap: invalid cookie.max_age %d (want >= 0)", cfg.Cookie.MaxAge)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Cookie.SameSite)) {
	case "", "lax", "strict":
	case "none":
		if !cfg.Cookie.Secure {
			return errors.New("bootstrap: cookie.same_site=none requires cookie.secure=true")
		}
	default:
		return fmt.Errorf("bootstrap: invalid cookie.same_site %q", cfg.Cookie.SameSite)
	}
	return nil
}

// validateRoutes cross-checks route guards against the JWT registry so a
// .Guard("typo") fails startup with an error instead of panicking inside Build.
func validateRoutes(app *axon.Application) error {
	reg := app.JWT()
	if reg == nil {
		return nil
	}
	known := map[string]bool{}
	for _, name := range reg.Names() {
		known[name] = true
	}
	for _, rt := range app.Router().Routes() {
		if rt.Guard != "" && !known[rt.Guard] {
			return fmt.Errorf("bootstrap: route %s %s references unknown jwt guard %q", rt.Method, rt.Path, rt.Guard)
		}
	}
	return nil
}

// staticHandler wraps next to serve existing files under dir for GET/HEAD
// (robots, favicon, .well-known, built assets) without registering a gin
// catch-all route (a root catch-all conflicts with every other GET route).
// Missing dir returns next unchanged; directories without index.html fall
// through (no directory listing).
func staticHandler(next http.Handler, dir string) http.Handler {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return next
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		clean := path.Clean("/" + strings.TrimPrefix(r.URL.Path, "/"))
		rel := strings.TrimPrefix(clean, "/")
		if rel == "" {
			rel = "index.html"
		}
		full := filepath.Join(root, filepath.FromSlash(rel))
		if within, err := filepath.Rel(root, full); err == nil && !strings.HasPrefix(within, "..") {
			if fi, err := os.Stat(full); err == nil {
				if fi.IsDir() {
					idx := filepath.Join(full, "index.html")
					if ifi, ierr := os.Stat(idx); ierr == nil && !ifi.IsDir() {
						http.ServeFile(w, r, idx)
						return
					}
				} else {
					http.ServeFile(w, r, full)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
