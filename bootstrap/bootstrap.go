// Package bootstrap assembles the composition root: config → logger →
// providers → router (core-architecture §3). It also owns the generic
// shutdown-hook and readiness-probe registries used by the serve command.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yekern/axon"
	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/bootstrap/internal/configcheck"
	"github.com/yekern/axon/bootstrap/internal/routerwire"
	"github.com/yekern/axon/bootstrap/internal/runtime"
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
	"github.com/yekern/axon/logger/ginadapter"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/notification"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/redis"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/sms"
	"github.com/yekern/axon/tracing"
	"github.com/yekern/axon/validate"
	"github.com/yekern/axon/view"
	"github.com/yekern/axon/vite"
	"github.com/yekern/axon/websocket"
)

type bootProfile int

const (
	bootProfileFull bootProfile = iota
	bootProfileMinimal
)

// Bootstrap builds the composition root (core §3): load config → logger →
// init logger → register providers → boot providers → assemble the router →
// validate. On any failure after resources are opened, it tears down whatever
// was started (close hooks + logger.Sync) so a failed boot never leaks pools,
// goroutines, or file handles.
func Bootstrap(opts Options) (*axon.Application, error) {
	return bootstrapWithProfile(opts, bootProfileFull)
}

// bootstrapMinimal loads config/logger/database/router and lightweight provider
// scaffolding for maintenance commands (migrate/seed/routes:list) without
// connecting Redis or starting WebSocket/cron/notification/queue components.
func bootstrapMinimal(opts Options) (*axon.Application, error) {
	return bootstrapWithProfile(opts, bootProfileMinimal)
}

func bootstrapWithProfile(opts Options, profile bootProfile) (*axon.Application, error) {
	unlockBoot := runtime.LockBoot()
	defer unlockBoot()
	app := axon.NewApplication(opts.Name, opts.Version)

	// Step 2: configuration.
	cfg, err := config.Load(opts.ConfigPath, config.WithSections(opts.ConfigSections...))
	if err != nil {
		return nil, err
	}
	// Close section TTL timers/watchers if boot fails before the lifecycle
	// defer/hook takes ownership.
	cleanupCfg := true
	defer func() {
		if cleanupCfg {
			cfg.Close()
		}
	}()
	prevActive := runtime.ActivateApplication(app)
	bootSucceeded := false
	defer func() {
		if bootSucceeded {
			return
		}
		app.Close()
		runtime.RestoreActiveApplication(app, prevActive)
	}()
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
	// Config-only safety checks run before any process-global state changes or
	// resource opens (fail fast).
	if err := configcheck.ValidateConfig(cfg); err != nil {
		return nil, err
	}
	appLoc := time.Local
	if cfg.App.Timezone != "" {
		loc, err := time.LoadLocation(cfg.App.Timezone)
		if err != nil {
			return nil, fmt.Errorf("bootstrap: invalid app.timezone %q: %w", cfg.App.Timezone, err)
		}
		appLoc = loc
	}
	if err := app.SetLocation(appLoc); err != nil {
		return nil, fmt.Errorf("bootstrap: %w", err)
	}
	if err := app.SetIDStrategy(cfg.App.IDStrategy); err != nil {
		return nil, fmt.Errorf("bootstrap: %w", err)
	}
	if err := app.SetSnowflakeNode(cfg.App.SnowflakeNode); err != nil {
		return nil, fmt.Errorf("bootstrap: %w", err)
	}

	// Snapshot process-global state before mutating it so a failed boot restores
	// the previous runtime environment.
	prevLocal := time.Local
	prevGinMode := gin.Mode()
	prevGinWriter, prevGinErrWriter := gin.DefaultWriter, gin.DefaultErrorWriter
	prevLogger := logger.Snapshot()
	prevTracing := tracing.Snapshot()
	prevDBEnv := database.CurrentEnv()
	prevDBStrategy := database.IDStrategy()
	prevDBNode := database.SnowflakeNodeID()
	epoch := runtime.ClaimGlobalEpoch()
	var (
		envApplied    bool
		ginRedirected bool
		loggerInited  bool
		dbChanged     bool
		success       bool
		appLoggerInst *logger.Instance
	)
	defer func() {
		if success {
			logger.Release(prevLogger)
			tracing.Release(prevTracing)
			return
		}
		owned := runtime.OwnsGlobalEpoch(epoch)
		if owned {
			// Restore tracing before app.Close runs the new provider's shutdown
			// hook: stale shutdown is owner-checked and cannot clobber the old
			// provider once restored.
			tracing.Restore(prevTracing)
		}
		app.Close()
		if !owned {
			return
		}
		if loggerInited {
			if appLoggerInst != nil {
				appLoggerInst.Sync()
				logger.RemoveInstance(appLoggerInst)
			} else {
				logger.Sync()
			}
		}
		if ginRedirected {
			if gin.DefaultWriter != prevGinWriter {
				gin.DefaultWriter = prevGinWriter
			}
			if gin.DefaultErrorWriter != prevGinErrWriter {
				gin.DefaultErrorWriter = prevGinErrWriter
			}
		}
		if envApplied {
			if time.Local != prevLocal {
				time.Local = prevLocal
			}
			if gin.Mode() != prevGinMode {
				gin.SetMode(prevGinMode)
			}
		}
		if dbChanged {
			if database.IDStrategy() != prevDBStrategy {
				database.SetIDStrategy(prevDBStrategy)
			}
			if database.CurrentEnv() != prevDBEnv {
				database.SetEnv(prevDBEnv)
			}
			if database.SnowflakeNodeID() != prevDBNode {
				_ = database.SetNodeID(prevDBNode)
			}
		}
		if loggerInited {
			logger.Restore(prevLogger)
		} else {
			logger.Release(prevLogger)
		}
	}()

	envApplied = true
	if err := applyEnv(app, cfg); err != nil {
		return nil, err
	}

	// Step 3: per-Application logger sink + compatibility global install.
	logInst, err := logger.New(cfg.Log)
	if err != nil {
		return nil, err
	}
	appLoggerInst = logInst
	loggerInited = true
	logger.Install(logInst)
	app.OnClose(func() {
		logInst.Sync()
		logger.RemoveInstance(logInst)
	})
	ginadapter.Redirect() // gin DefaultWriter/ErrorWriter share the zap sink (logger.md §2)
	ginRedirected = true
	app.SetLogger(logInst.Logger())
	if opts.Logger != nil {
		if err := app.SetLogger(opts.Logger); err != nil {
			return nil, err
		}
	}
	dbChanged = true
	database.SetIDStrategy(cfg.App.IDStrategy)
	database.SetEnv(cfg.App.Env)
	if err := database.SetNodeID(cfg.App.SnowflakeNode); err != nil {
		return nil, fmt.Errorf("bootstrap: %w", err)
	}

	// Config section TTL timers/watchers stop with the app lifecycle.
	app.OnClose(app.Config().Close)
	cleanupCfg = false

	if profile == bootProfileMinimal {
		if err := assembleMinimal(app, cfg); err != nil {
			return nil, err
		}
		app.SealCore()
		for i, p := range opts.Providers {
			if err := p(app); err != nil {
				return nil, fmt.Errorf("bootstrap: provider %d: %w", i, err)
			}
		}
		if err := routerwire.ValidateRoutes(app); err != nil {
			return nil, err
		}
		app.Seal()
		success = true
		bootSucceeded = true
		return app, nil
	}

	// Tracing provider (OTLP when enabled; no-op otherwise). Per-Application
	// instance is installed globally for compatibility and injected into this
	// Application's requests/hooks; closing one App never shuts down another.
	tcfg := cfg.Tracing
	if tcfg.ServiceName == "" {
		tcfg.ServiceName = cfg.App.Name
	}
	traceInst, err := tracing.New(tcfg)
	if err != nil {
		return nil, fmt.Errorf("bootstrap: %w", err)
	}
	if traceInst.Enabled() {
		tracing.Install(traceInst)
	}
	app.OnClose(func() {
		tracing.RemoveInstance(traceInst)
		traceInst.Shutdown()
	})

	// Create the router (fixed middleware) before business providers mount
	// routes (core-architecture §3 step 6).
	if err := routerwire.CreateRouter(app, traceInst); err != nil {
		return nil, err
	}

	// Step 4: assemble the built-in singletons in dependency order — flat
	// construction, no service container. Each resource registers its close
	// hook as it is created, so a mid-assembly failure tears down what opened.
	var defaults assembledDefaults
	if err := assemble(app, cfg, opts, &defaults, traceInst); err != nil {
		return nil, err
	}

	// Readiness probes (close hooks are registered inside assemble).
	registerProbes(app)
	// Core dependencies are now fixed; Providers may mount routes and adjust
	// non-core compatibility shims, but must not replace core dependencies.
	app.SealCore()

	// Step 5: business providers mount routes and override defaults.
	for i, p := range opts.Providers {
		if err := p(app); err != nil {
			return nil, fmt.Errorf("bootstrap: provider %d: %w", i, err)
		}
	}

	// Tracing hooks run after providers so provider-built/overridden abilities
	// are instrumented too; hooks are no-ops when tracing is disabled.
	if traceInst.Enabled() {
		if m := app.Database(); m != nil {
			for _, name := range m.Names() {
				tracing.OnGorm(m.DB(name))
			}
		}
		if hc := app.HTTPClient(); hc != nil {
			tracing.OnHTTPClient(hc.HTTPClient())
		}
	}

	// Rebind built-in orchestrators to the final ability instances so provider
	// options (Options.Queue/Mailer/SMS/WebSocket) take effect. Custom
	// dispatchers/notifiers installed via Options are left untouched.
	if defaults.dispatcher != nil && app.EventDispatcher() == defaults.dispatcher {
		if q := app.Queue(); q != nil {
			defaults.dispatcher.SetQueue(q, cfg.App.Name+".events")
		}
	}
	if defaults.notifier != nil && app.Notifier() == defaults.notifier {
		defaults.notifier.Rebind(app.Mailer(), app.SMS(), app.WebSocket(), app.Queue())
		defaults.notifier.SetDefaultDedupStore(app.Cache(), 0)
	}

	// Step 6: finalize the router (auth factories, websocket hub, rate limit,
	// health routes) now that business providers have run.
	if err := routerwire.FinalizeRouter(app, routerwire.Defaults{UserLimiter: defaults.userLimiter}); err != nil {
		return nil, err
	}
	if err := routerwire.ValidateRoutes(app); err != nil {
		return nil, err
	}
	// Materialize routes during bootstrap so invalid contracts (Raw+Auth,
	// missing auth/perm factories) and gin radix-tree conflicts become startup
	// errors instead of a panic on the first serve request.
	if err := app.Router().Build(); err != nil {
		return nil, fmt.Errorf("bootstrap: router: %w", err)
	}
	// Providers have finished and the final dependency graph is materialized;
	// freeze runtime setters before returning the app for serving/commands.
	app.Seal()

	success = true
	bootSucceeded = true
	return app, nil
}

// applyEnv applies process-level Gin mode/proxy settings. T80a keeps the
// Application timezone scoped on the Application (and its DB connections)
// instead of mutating process-global time.Local, which otherwise races with
// background goroutines of another running Application.
func applyEnv(_ *axon.Application, cfg *config.Config) error {
	if cfg.App.Timezone != "" {
		if _, err := time.LoadLocation(cfg.App.Timezone); err != nil {
			return fmt.Errorf("bootstrap: invalid app.timezone %q: %w", cfg.App.Timezone, err)
		}
	}
	// Gin mode is a process-global setting applied when an Application begins
	// serving (runtime.BeginServing). Bootstrap alone does not mutate it, so
	// building multiple Applications cannot race or leak process-wide Gin
	// state; serving two Applications with incompatible env modes is rejected
	// explicitly.
	return nil
}

// registerProbes wires the DB/Redis readiness probes. Close hooks are
// registered inside assemble, one per resource as it is created.
func registerProbes(app *axon.Application) {
	// Bound built-in readiness probes so /readyz cannot hang behind a stalled
	// dependency; custom probes registered through RegisterProbe own their
	// timeout policy.
	const probeTimeout = 2 * time.Second
	probeCtx := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), probeTimeout)
	}
	app.RegisterProbe("database", func() error {
		db := app.DB()
		if db == nil {
			return errors.New("database unavailable")
		}
		sqlDB, err := db.DB()
		if err != nil {
			return err
		}
		ctx, cancel := probeCtx()
		defer cancel()
		return sqlDB.PingContext(ctx)
	})
	app.RegisterProbe("redis", func() error {
		if cfg := app.Config(); cfg != nil && !cfg.Redis.IsEnabled() {
			return nil
		}
		rc := app.Redis()
		if rc == nil {
			return errors.New("redis unavailable")
		}
		ctx, cancel := probeCtx()
		defer cancel()
		return rc.Ping(ctx).Err()
	})
	app.RegisterProbe("cron", func() error {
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
	app.RegisterProbe("queue", func() error {
		if cfg := app.Config(); cfg != nil && !cfg.Queue.IsEnabled() {
			return nil
		}
		q := app.Queue()
		if q == nil {
			return errors.New("queue unavailable")
		}
		if p, ok := q.(queue.Prober); ok {
			ctx, cancel := probeCtx()
			defer cancel()
			return p.Probe(ctx)
		}
		return nil
	})
}

// assembledDefaults records framework-built orchestrators that bootstrap
// rebinds after providers may have overridden their dependencies.
type assembledDefaults struct {
	dispatcher  *event.Dispatcher
	notifier    *notification.Notifier
	userLimiter *middleware.RateLimiter
}

// sameInstance reports whether a and b refer to the same dynamic value without
// panicking on non-comparable interface implementations.
func sameInstance(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() || !va.Type().Comparable() {
		return false
	}
	return va.Interface() == vb.Interface()
}

func closeCacheBackend(cl cache.CacheInterface) {
	switch x := cl.(type) {
	case nil:
	case interface{ Close() }:
		x.Close()
	case interface{ Close() error }:
		_ = x.Close()
	}
}

// assembleMinimal constructs only what maintenance commands and their providers
// need: database, router and lightweight event/cron scaffolds backed by an
// in-memory cache. It never dials Redis, initializes tracing, starts cron, or
// constructs WebSocket/notification/queue components.
func assembleMinimal(app *axon.Application, cfg *config.Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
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
	db.SetScope(database.Scope{
		Env:           cfg.App.Env,
		IDStrategy:    app.IDStrategy(),
		SnowflakeNode: app.SnowflakeNode(),
		Location:      app.Location(),
		Cipher:        app.Cipher(),
	})
	app.SetDatabase(db)
	app.OnClose(func() {
		if m := app.Database(); m != nil && m != db {
			_ = m.Close()
		}
	})
	app.OnClose(func() { _ = db.Close() })
	if err := db.Validate(ctx); err != nil {
		return err
	}
	if err := routerwire.CreateRouter(app, nil); err != nil {
		return err
	}
	memCfg := config.CacheConfig{Driver: "memory", DefaultTTL: cfg.Cache.DefaultTTL}
	memCache, err := cache.New(memCfg, nil)
	if err != nil {
		return fmt.Errorf("bootstrap: minimal cache: %w", err)
	}
	app.SetCache(memCache)
	app.OnClose(func() { closeCacheBackend(memCache) })

	dispatcher := event.NewDispatcher()
	app.SetEventDispatcher(dispatcher)
	app.OnClose(dispatcher.Close)

	scheduler := cron.NewWithLocation(cfg.Cron, app.Logger(), memCache, app.Location())
	app.SetCron(scheduler)
	app.OnClose(scheduler.Stop)
	return nil
}

// assemble constructs the built-in singletons in dependency order (database →
// redis → cache → jwt/authorizer → filesystem) and stores them on the app —
// flat assembly, no service container, no Register/Boot two-phase.
func assemble(app *axon.Application, cfg *config.Config, opts Options, defaults *assembledDefaults, traceInst *tracing.Instance) error {
	// Bound the startup connectivity check so an unreachable database cannot
	// hang boot indefinitely (driver-level connect timeouts vary).
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// cipher (app.key): the one required key. Missing → fail startup, no
	// half-boot (crypt.md §2); Options.Cipher may inject one at construction.
	var cipher *crypt.Cipher
	if opts.Cipher != nil {
		cipher = opts.Cipher
	} else {
		if cfg.App.Key == "" {
			return errors.New("bootstrap: app.key is required (run key:generate, or set AXON_APP_KEY)")
		}
		var err error
		cipher, err = crypt.NewCipherFromConfig(cfg.App.Key, cfg.App.PreviousKey, cfg.App.PreviousKeys)
		if err != nil {
			return fmt.Errorf("bootstrap: crypt: %w", err)
		}
	}
	prevCipher := crypt.Default()
	crypt.SetDefault(cipher)
	app.OnClose(func() {
		// Only restore if this application's cipher still owns the default;
		// a later application's cipher must not be clobbered.
		crypt.CompareAndSwapDefault(cipher, prevCipher)
	})
	app.SetCipher(cipher)
	cookieMgr := opts.Cookie
	if cookieMgr == nil {
		cookieMgr = cookie.New(cfg.Cookie, cipher)
	}
	app.SetCookie(cookieMgr)

	// log.gorm_level is the default for connections that do not set their own.
	if cfg.Log.GormLevel != "" {
		for name, conn := range cfg.Database.Connections {
			if conn.LogLevel == "" {
				conn.LogLevel = cfg.Log.GormLevel
				cfg.Database.Connections[name] = conn
			}
		}
	}
	db := opts.Database
	if db == nil {
		var err error
		db, err = database.NewManager(cfg.Database, cfg.Log.SlowSQL)
		if err != nil {
			return fmt.Errorf("bootstrap: database: %w", err)
		}
	}
	db.SetScope(database.Scope{
		Env:           cfg.App.Env,
		IDStrategy:    app.IDStrategy(),
		SnowflakeNode: app.SnowflakeNode(),
		Location:      app.Location(),
		Cipher:        app.Cipher(),
	})
	// Store the manager before Validate so a validation failure still closes
	// any pools it opened. The second hook closes a provider override; the
	// captured instance is always closed even if the getter was never set.
	app.SetDatabase(db)
	app.OnClose(func() {
		if m := app.Database(); m != nil && m != db {
			_ = m.Close()
		}
	})
	app.OnClose(func() { _ = db.Close() })
	if err := db.Validate(ctx); err != nil {
		return err
	}

	rc := opts.Redis
	if rc == nil && cfg.Redis.IsEnabled() {
		rc = redis.New(cfg.Redis)
	}
	if rc != nil {
		// Store the client before Ping so a ping failure still closes its pools.
		app.SetRedis(rc)
		app.OnClose(func() {
			if c := app.Redis(); c != nil && c != rc {
				_ = c.Close()
			}
		})
		app.OnClose(func() { _ = rc.Close() })
		if err := rc.Ping(ctx).Err(); err != nil {
			return fmt.Errorf("bootstrap: redis: %w", err)
		}
	}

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
	app.OnClose(func() {
		if cur := app.Cache(); cur != nil && !sameInstance(cur, c) {
			closeCacheBackend(cur)
		}
	})
	app.OnClose(func() { closeCacheBackend(c) })
	if cfg.App.Env == "production" {
		if _, ok := c.(cache.DistributedLockStore); !ok {
			app.Logger().Warn("cache backend is process-local; session/captcha/permissions/rate-limit are not shared across instances",
				zap.String("cache.driver", cfg.Cache.Driver))
		}
	}

	j := opts.JWT
	if j == nil && cfg.JWT.IsEnabled() {
		var err error
		j, err = auth.NewGuardRegistry(cfg.JWT, c)
		if err != nil {
			return fmt.Errorf("bootstrap: jwt: %w", err)
		}
	}
	if j != nil {
		app.SetJWT(j)
	}

	var authorizer auth.Authorizer = auth.NewRBACAuthorizer(c, nil, 0, 5*time.Minute)
	if opts.Authorizer != nil {
		authorizer = opts.Authorizer
	}
	app.SetAuthorizer(authorizer)

	var fs *filesystem.Filesystem
	if opts.Filesystem != nil {
		fs = opts.Filesystem
	} else {
		if err := filesystem.CheckProduction(cfg.Storage, cfg.App.Env); err != nil {
			return err
		}
		var err error
		fs, err = filesystem.New(cfg.Storage, cfg.App.URL, opts.FilesystemDrivers...)
		if err != nil {
			return fmt.Errorf("bootstrap: filesystem: %w", err)
		}
	}
	app.SetFilesystem(fs)

	// outbound HTTP client (timeouts/retries/pool/TLS; tracing transport is
	// attached after providers via OnHTTPClient).
	hc := opts.HTTPClient
	if hc == nil {
		hc = httpclient.New(cfg.HttpClient, app.Logger())
	}
	app.SetHTTPClient(hc)
	// Close both the built client and any provider override.
	app.OnClose(func() {
		if client := app.HTTPClient(); client != nil && client != hc {
			client.CloseIdleConnections()
		}
	})
	app.OnClose(func() { hc.CloseIdleConnections() })

	// queue (reuses the redis client; T14 adds rocketmq/rabbitmq/nsq drivers).
	var q queue.Queue
	if opts.Queue != nil {
		q = opts.Queue
	} else if cfg.Queue.IsEnabled() {
		if err := queue.CheckProduction(cfg.Queue, cfg.App.Env); err != nil {
			return fmt.Errorf("bootstrap: queue: %w", err)
		}
		if cfg.App.Env == "production" {
			switch cfg.Queue.Driver {
			case "nsq", "rocketmq":
				app.Logger().Warn("queue driver is experimental and has not been verified against a real broker; batch ack/failover semantics require independent integration acceptance",
					zap.String("queue.driver", cfg.Queue.Driver))
			}
		}
		var err error
		q, err = queue.NewWithDeps(cfg.Queue, queue.Deps{Redis: rc, DB: app.DB(), Env: cfg.App.Env}, opts.QueueDrivers...)
		if err != nil {
			return fmt.Errorf("bootstrap: queue: %w", err)
		}
	}
	if q != nil {
		// Wrap before event/notification consume the queue so those paths are
		// traced too (no-op unchanged when tracing is disabled).
		if traceInst != nil && traceInst.Enabled() {
			q = tracing.OnQueue(q)
		}
		app.SetQueue(q)
		app.OnClose(func() {
			if cur := app.Queue(); cur != nil && !sameInstance(cur, q) {
				_ = cur.Close()
			}
		})
		app.OnClose(func() { _ = q.Close() })
	}

	// event dispatcher (bridged to <app>.events via the queue).
	dispatcher := opts.EventDispatcher
	if dispatcher == nil {
		if q != nil {
			dispatcher = event.NewDispatcher(event.WithQueue(q, cfg.App.Name+".events"))
		} else {
			dispatcher = event.NewDispatcher()
		}
		if defaults != nil {
			defaults.dispatcher = dispatcher
		}
	}
	app.SetEventDispatcher(dispatcher)
	app.OnClose(func() {
		if d := app.EventDispatcher(); d != nil && d != dispatcher {
			d.Close()
		}
	})
	app.OnClose(func() { dispatcher.Close() })

	// i18n (locale files; missing/malformed → startup failure).
	m := opts.I18n
	if m == nil && cfg.I18n.IsEnabled() {
		var err error
		m, err = i18n.New(cfg.I18n)
		if err != nil {
			return fmt.Errorf("bootstrap: i18n: %w", err)
		}
	}
	app.SetI18n(m)

	// validator (struct-tag validation with i18n-backed messages).
	validator := opts.Validator
	if validator == nil {
		validator = validate.New(m)
	}
	app.SetValidator(validator)

	// captcha (image mode; answers live in the configured cache backend).
	captchaSvc := opts.Captcha
	if captchaSvc == nil {
		var err error
		captchaSvc, err = captcha.New(cfg.Captcha, c)
		if err != nil {
			return fmt.Errorf("bootstrap: captcha: %w", err)
		}
	}
	app.SetCaptcha(captchaSvc)

	// sms (log driver for local development; cloud vendors are injected via
	// Options.SmsDrivers in T21).
	smsSender := opts.SMS
	if smsSender == nil {
		var err error
		smsSender, err = sms.New(&cfg.Sms, opts.SmsDrivers...)
		if err != nil {
			return fmt.Errorf("bootstrap: sms: %w", err)
		}
	}
	app.SetSMS(smsSender)

	// mail (log driver for local development; smtp and cloud vendors are
	// injected via Options.MailDrivers).
	mailer := opts.Mailer
	if mailer == nil {
		var err error
		mailer, err = mail.New(&cfg.Mail, opts.MailDrivers...)
		if err != nil {
			return fmt.Errorf("bootstrap: mail: %w", err)
		}
	}
	app.SetMailer(mailer)

	// Rate limiting (T27): ip-keyed runs in the global slot before
	// Session/CSRF (and before provider middleware), so rejected CSRF/auth
	// floods are still throttled and throttled requests do not create sessions.
	// user/ip+user run the identity dimension post-auth, while CheckFallback
	// covers pre-auth rejections (CSRF/413/permissions) in the anonymous IP
	// bucket; authenticated requests are never double-counted.
	var userLimiter *middleware.RateLimiter
	if cfg.RateLimit.Enabled {
		switch cfg.RateLimit.KeyBy {
		case "user", "ip+user":
			var err error
			userLimiter, err = middleware.NewRateLimiter(cfg.RateLimit, app.Redis())
			if err != nil {
				return fmt.Errorf("bootstrap: rate limit: %w", err)
			}
			if defaults != nil {
				defaults.userLimiter = userLimiter
			}
			if r := app.Router(); r != nil {
				r.SetPayloadTooLargeHook(userLimiter.CheckFallback)
			}
		default:
			rl, err := middleware.NewRateLimiter(cfg.RateLimit, app.Redis())
			if err != nil {
				return fmt.Errorf("bootstrap: rate limit: %w", err)
			}
			if r := app.Router(); r != nil {
				r.Use(rl.Middleware())
				r.SetPayloadTooLargeHook(rl.Check)
			}
		}
	}

	// session (server-side, values stored in the configured cache backend).
	sessionMgr := opts.Session
	if sessionMgr == nil {
		sessionMgr = session.New(c, cfg.Session)
	}
	app.SetSession(sessionMgr)
	if r := app.Router(); r != nil {
		// Fixed middleware order (middleware.md §1): Session (#7) before CSRF (#8);
		// MethodOverride (#9) rewrites _method before gin matches the route.
		r.UseBeforeRouting(middleware.MethodOverride())
		r.Use(middleware.SessionProvider(func() *session.Manager { return app.Session() }))
		var csrfFailure []func(*router.Context) bool
		if userLimiter != nil {
			csrfFailure = append(csrfFailure, userLimiter.CheckFallback)
		}
		r.Use(middleware.CSRF(cfg.Csrf, csrfFailure...))
	}

	// view renderer (server-side html/template; optional when the directory
	// does not exist, e.g. API-only apps). Bootstrap injects the request-bound
	// template context through Context.Render.
	if opts.View != nil {
		app.SetView(opts.View)
	} else if cfg.View.Dir != "" {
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
	scheduler := opts.Cron
	if scheduler == nil {
		if cfg.Cron.Enabled && cfg.Cron.LockTTL > 0 {
			if _, ok := c.(cache.DistributedLockStore); !ok {
				if cfg.App.Env == "production" {
					return errors.New("bootstrap: cron distributed lock requires a multi-instance cache backend (redis or database) in production")
				}
				app.Logger().Warn("cron: distributed lock requires a multi-instance cache backend (redis or database); memory/ristretto is single-instance only",
					zap.String("cache.driver", cfg.Cache.Driver))
			}
		}
		scheduler = cron.NewWithLocation(cfg.Cron, app.Logger(), c, app.Location())
	}
	app.SetCron(scheduler)
	app.OnClose(func() {
		if s := app.Cron(); s != nil && s != scheduler {
			s.Stop()
		}
	})
	app.OnClose(func() { scheduler.Stop() })

	// websocket hub (redis bus when enabled and available).
	wsMgr := opts.WebSocket
	if wsMgr != nil {
		app.SetWebSocket(wsMgr)
	} else if cfg.WS.IsEnabled() {
		var bus websocket.Bus
		if cfg.WS.BusEnabled && app.Redis() != nil {
			channel := strings.TrimSpace(cfg.WS.BusChannel)
			if channel == "" {
				appName := strings.TrimSpace(app.Name())
				if appName == "" {
					appName = cfg.App.Name
				}
				channel = websocket.DefaultBusChannel(appName, cfg.App.Env)
			}
			bus = websocket.NewRedisBus(app.Redis(), channel)
		}
		wsMgr = websocket.NewManager(cfg.WS, bus)
		app.SetWebSocket(wsMgr)
	}
	if wsMgr != nil {
		app.OnClose(func() {
			if m := app.WebSocket(); m != nil && m != wsMgr {
				m.Close()
			}
		})
		app.OnClose(func() { wsMgr.Close() })
	}

	// notification orchestrator (mail/sms/websocket + queue for async; cache
	// backing per-channel delivery dedup is rebound after providers).
	notifier := opts.Notifier
	if notifier == nil {
		notifier = notification.New(app.Mailer(), app.SMS(), wsMgr, app.Queue())
		if defaults != nil {
			defaults.notifier = notifier
		}
	}
	app.SetNotifier(notifier)

	return nil
}
