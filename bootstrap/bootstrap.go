// Package bootstrap assembles the composition root: config → logger →
// providers → router (core-architecture §3). It also owns the generic
// shutdown-hook and readiness-probe registries used by the serve command.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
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

// RunCloseHooks executes close hooks in reverse registration order.
func RunCloseHooks() {
	hooksMu.Lock()
	hooks := append([]func(){}, closeHooks...)
	hooksMu.Unlock()
	for i := len(hooks) - 1; i >= 0; i-- {
		hooks[i]()
	}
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

// Bootstrap builds the composition root (core §3 steps 1–6): load config →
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
	// Code-level config runs after the file/env so it takes precedence, and
	// before the safety checks so its changes are validated too.
	if opts.Configure != nil {
		if err := opts.Configure(cfg); err != nil {
			return nil, fmt.Errorf("bootstrap: configure: %w", err)
		}
		// Configure may have changed app.env; re-derive the production logging
		// preset (explicit format/output are never overwritten).
		cfg.ApplyProductionLogPreset()
	}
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

	// Create the router before provider Boot so business providers can register
	// routes in Boot (core-architecture §3 step 6).
	if err := createRouter(app); err != nil {
		return nil, err
	}

	// Steps 4–5: register then boot all providers (builtins + business).
	all := append(builtins(), opts.Providers...)
	for _, p := range all {
		if err := p.Register(app); err != nil {
			return nil, fmt.Errorf("bootstrap: register %s: %w", p.Name(), err)
		}
	}

	// Lifecycle hooks are registered before Boot so a partial Boot failure still
	// tears down DB/Redis that earlier providers opened (reverse order runs
	// provider hooks, then Redis, then DB).
	registerLifecycle(app)

	success := false
	defer func() {
		if !success {
			RunCloseHooks()
			logger.Sync()
		}
	}()

	for _, p := range all {
		if err := p.Boot(app); err != nil {
			return nil, fmt.Errorf("bootstrap: boot %s: %w", p.Name(), err)
		}
	}

	// Step 6: finalize the router (auth factories, websocket hub, rate limit,
	// health routes) now that providers have booted.
	if err := finalizeRouter(app); err != nil {
		return nil, err
	}
	if err := validateRoutes(app); err != nil {
		return nil, err
	}

	app.SetCommands(opts.Commands)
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

// registerLifecycle wires the DB/Redis/cache close hooks and readiness probes.
func registerLifecycle(app *axon.Application) {
	OnClose(func() {
		if db := app.Database(); db != nil {
			_ = db.Close()
		}
	})
	OnClose(func() {
		if rc := app.Redis(); rc != nil {
			_ = rc.Close()
		}
	})
	OnClose(func() {
		// Backends that hold background resources (ristretto) get torn down.
		if cl, ok := app.Cache().(interface{ Close() }); ok {
			cl.Close()
		}
	})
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
}

// createRouter builds the router before provider Boot so business providers
// can register routes in Boot (core-architecture §3 step 6).
func createRouter(app *axon.Application) error {
	cfg := app.Config()
	r := router.NewRouter(cfg.App.URL)
	if err := r.SetTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		return fmt.Errorf("bootstrap: invalid server.trusted_proxies: %w", err)
	}
	// Fixed framework middleware (middleware.md §1), registered before provider
	// Boot so business middleware registered in Boot runs after them. AccessLog
	// is outermost so it observes the final status even after Recovery writes 5xx.
	r.Use(middleware.AccessLog())
	r.Use(middleware.Recovery())
	r.Use(middleware.RequestID())
	r.Use(middleware.CORS(cfg.Cors))
	r.Use(middleware.BodyLimit(cfg.Server.MaxBodyBytes))
	app.SetRouter(r)
	// Bind the router as a well-known singleton so business providers can resolve
	// it from the container (container.Application does not expose Router() —
	// doing so would make container import router and invite an import cycle).
	return app.Container().Instance("router", r)
}

// finalizeRouter applies auth factories, the websocket hub, rate limiting, and
// health routes after providers have booted.
func finalizeRouter(app *axon.Application) error {
	cfg := app.Config()
	r := app.Router()

	if app.JWT() != nil {
		authz, err := container.Resolve[auth.Authorizer](app.Container(), "authorizer")
		if err != nil {
			return fmt.Errorf("bootstrap: authorizer: %w", err)
		}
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

	// websocket hub (redis bus when enabled and available).
	var bus websocket.Bus
	if cfg.WS.BusEnabled && app.Redis() != nil {
		bus = websocket.NewRedisBus(app.Redis(), "ws:bus")
	}
	mgr := websocket.NewManager(cfg.WS, bus)
	r.SetWebSocket(mgr)
	OnClose(mgr.Close)

	// Per-request service injection (core-architecture §4.1): bootstrap provides
	// the injector that stores resolved singletons into the request KV.
	r.SetServices(func(c *router.Context) {
		c.Set("db", app.DB())
		c.Set("cache", app.Cache())
		c.Set("redis", app.Redis())
		c.Set("logger", app.Logger())
		c.Set("config", app.Config())
	})

	registerHealthRoutes(r)
	return nil
}

func registerHealthRoutes(r *router.Router) {
	r.GET("/healthz", func(c *router.Context) {
		c.Status(200)
	})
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
	})
}

// validateConfig runs config-only startup safety checks before any resource is
// opened. Production-only checks that depend on abilities not yet implemented
// (crypt/sms/mail — T16/T20/T22) are added alongside those tasks.
func validateConfig(cfg *config.Config) error {
	for _, o := range cfg.Cors.AllowedOrigins {
		if o == "*" && cfg.Cors.AllowCredentials {
			return errors.New("bootstrap: cors.allowed_origins '*' cannot be combined with allow_credentials=true")
		}
	}
	if cfg.App.Env == "production" && cfg.App.Key == "" {
		return errors.New("bootstrap: app.key is required in production")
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

// mountStatic serves the public/ directory at / (robots, favicon, .well-known,
// static assets). Missing directory is not an error; directory listing is
// disabled.
func mountStatic(r *router.Router, dir string) {
	if _, err := os.Stat(dir); err != nil {
		return
	}
	// Serve the public/ tree under a catch-all. No exact "/" route is
	// registered (a business GET "/" would collide with it); http.FileServer
	// serves index.html for "/" through the catch-all. Directory listing is
	// disabled by FileServer.
	fs := http.Dir(dir)
	r.GET("/*filepath", func(c *router.Context) {
		http.FileServer(fs).ServeHTTP(c.Writer, c.Request)
	})
}
