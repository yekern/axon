// Package bootstrap assembles the composition root: config → logger →
// providers → router (core-architecture §3). It also owns the generic
// shutdown-hook and readiness-probe registries used by the serve command.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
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
	"github.com/yekern/axon/logger/ginadapter"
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
	// bootMu serializes process-global bootstrap mutations (time.Local, gin
	// mode, logger, tracing, database globals, activeApp). Overlapping boot
	// attempts therefore run sequentially instead of corrupting shared state.
	bootMu sync.Mutex

	// Global-state ownership epoch: a failed boot may restore its snapshot
	// only while it still owns the globals it changed, so a rollback can never
	// overwrite a newer Application's configuration.
	globalOwnershipMu sync.Mutex
	globalEpoch       uint64

	activeMu    sync.RWMutex
	activeApp   *axon.Application
	servingMu   sync.RWMutex
	servingApps = make(map[*axon.Application]string)
	// fallbackApp stores package-level compatibility hooks/probes registered
	// when no Application is active (for example a bootless business command).
	fallbackApp = axon.NewApplication("bootstrap-fallback", "")
)

func claimGlobalEpoch() uint64 {
	globalOwnershipMu.Lock()
	globalEpoch++
	epoch := globalEpoch
	globalOwnershipMu.Unlock()
	return epoch
}

func ownsGlobalEpoch(epoch uint64) bool {
	globalOwnershipMu.Lock()
	defer globalOwnershipMu.Unlock()
	return globalEpoch == epoch
}

func activateApplication(app *axon.Application) *axon.Application {
	activeMu.Lock()
	prev := activeApp
	if prev != nil && prev.Closed() {
		prev = nil
	}
	activeApp = app
	activeMu.Unlock()
	return prev
}

func restoreActiveApplication(app, prev *axon.Application) {
	activeMu.Lock()
	if activeApp == app {
		if prev != nil && prev.Closed() {
			prev = nil
		}
		activeApp = prev
	}
	activeMu.Unlock()
}

func clearActiveApplication(app *axon.Application) {
	activeMu.Lock()
	if activeApp == app {
		activeApp = nil
	}
	activeMu.Unlock()
}

// beginServing reserves the process-global Gin mode for app while its HTTP
// server is running. Gin mode is a process-wide setting, so two concurrently
// serving Applications with different env classes (local/dev debug vs
// production release) are rejected with an explicit conflict error.
func beginServing(app *axon.Application) (func(), error) {
	mode := modeForEnv(app.Env())
	servingMu.Lock()
	for other, otherMode := range servingApps {
		if other == app || other.Closed() {
			delete(servingApps, other)
			continue
		}
		if otherMode != mode {
			servingMu.Unlock()
			return nil, fmt.Errorf("bootstrap: gin mode is process-global; cannot serve %q (mode=%s) while active application %q (mode=%s) is serving",
				app.Name(), mode, other.Name(), otherMode)
		}
	}
	servingApps[app] = mode
	servingMu.Unlock()
	gin.SetMode(mode)
	return func() {
		servingMu.Lock()
		delete(servingApps, app)
		servingMu.Unlock()
	}, nil
}

func currentActiveApplication() *axon.Application {
	activeMu.RLock()
	app := activeApp
	activeMu.RUnlock()
	if app != nil && app.Closed() {
		activeMu.Lock()
		if activeApp == app {
			activeApp = nil
		}
		activeMu.Unlock()
		return nil
	}
	return app
}

func lifecycleApplication() *axon.Application {
	if app := currentActiveApplication(); app != nil {
		return app
	}
	return fallbackApp
}

// OnClose is the package-level compatibility shim for registering a close hook.
// It targets the currently active Application (the app being bootstrapped or the
// most recently bootstrapped one); with no active Application it targets a
// fallback lifecycle used by bootless commands. New code should prefer
// Application.OnClose so multiple applications stay isolated.
func OnClose(fn func()) { lifecycleApplication().OnClose(fn) }

// RegisterProbe is the package-level compatibility shim for readiness probes.
// It targets the active Application when present, otherwise the fallback lifecycle.
func RegisterProbe(name string, fn func() error) {
	lifecycleApplication().RegisterProbe(name, fn)
}

func closeApplication(app *axon.Application) {
	if app == nil {
		return
	}
	app.Close()
	clearActiveApplication(app)
}

// RunCloseHooks executes the active Application's close hooks in reverse order
// (or the fallback lifecycle when no Application is active). Hooks are consumed,
// so repeated calls are no-ops.
func RunCloseHooks() {
	if app := currentActiveApplication(); app != nil {
		closeApplication(app)
	}
	fallbackApp.Close()
}

// shutdownBooted tears down a booted app for non-serve commands: close hooks
// are consumed (idempotent) and the logger is flushed.
func shutdownBooted() {
	RunCloseHooks()
	logger.Sync()
}

// RunProbes runs the active Application's readiness probes (or the fallback
// lifecycle when none is active), returning failures keyed by name. The /readyz
// route calls Application.RunProbes directly so multi-app routing stays isolated.
func RunProbes() map[string]error {
	if app := currentActiveApplication(); app != nil {
		return app.RunProbes()
	}
	return fallbackApp.RunProbes()
}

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
	bootMu.Lock()
	defer bootMu.Unlock()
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
	prevActive := activateApplication(app)
	bootSucceeded := false
	defer func() {
		if bootSucceeded {
			return
		}
		app.Close()
		restoreActiveApplication(app, prevActive)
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
	if err := validateConfig(cfg); err != nil {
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
	epoch := claimGlobalEpoch()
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
		owned := ownsGlobalEpoch(epoch)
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
		if err := validateRoutes(app); err != nil {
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
	if err := createRouter(app, traceInst); err != nil {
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
	if err := finalizeRouter(app, &defaults); err != nil {
		return nil, err
	}
	if err := validateRoutes(app); err != nil {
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
	// serving (beginServing). Bootstrap alone does not mutate it, so building
	// multiple Applications cannot race or leak process-wide Gin state; serving
	// two Applications with incompatible env modes is rejected explicitly.
	return nil
}

func modeForEnv(env string) string {
	if env == "production" {
		return gin.ReleaseMode
	}
	return gin.DebugMode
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

// createRouter builds the router (fixed middleware) before business providers
// mount routes (core-architecture §3 step 4).
func createRouter(app *axon.Application, traceInst *tracing.Instance) error {
	cfg := app.Config()
	r := router.NewRouter(cfg.App.URL)
	r.SetPolicyRegistry(app.PolicyRegistry())
	r.SetMaxBodyBytes(cfg.Server.MaxBodyBytes)
	if err := r.SetTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		return fmt.Errorf("bootstrap: invalid server.trusted_proxies: %w", err)
	}
	// Fixed framework middleware (middleware.md §1), registered before provider
	// assembly so business middleware registered later runs after them. The
	// outermost scope middleware binds this Application's logger/tracer to the
	// request context so concurrent Applications never share request routing.
	r.Use(func(c *router.Context) {
		ctx := c.Request.Context()
		if l := app.Logger(); l != nil {
			ctx = logger.WithLogger(ctx, l)
		}
		if traceInst != nil && traceInst.Enabled() {
			ctx = tracing.WithProvider(ctx, traceInst.Provider())
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.Use(middleware.AccessLog())
	r.Use(middleware.Recovery())
	r.Use(middleware.RequestID())
	if traceInst != nil && traceInst.Enabled() {
		r.Use(middleware.Tracing())
	}
	r.Use(middleware.CORS(cfg.Cors))
	r.Use(middleware.BodyLimit(cfg.Server.MaxBodyBytes))
	r.Use(middleware.Lang(cfg.I18n.Default))
	app.SetRouter(r)
	return nil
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
	if err := createRouter(app, nil); err != nil {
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

// finalizeRouter applies auth factories, the websocket hub, rate limiting, and
// health routes after business providers have run.
func finalizeRouter(app *axon.Application, defaults *assembledDefaults) error {
	r := app.Router()

	var userLimiter *middleware.RateLimiter
	if defaults != nil {
		userLimiter = defaults.userLimiter
	}
	if userLimiter != nil {
		// user/ip+user rate limiting needs the authenticated identity, so it
		// runs in the post-auth slot. Auth/permission failures use the IP
		// fallback bucket so pre-auth rejections are throttled without
		// double-counting authenticated requests.
		r.SetPostAuth(userLimiter.Middleware())
	}

	if app.JWT() != nil {
		authz := app.Authorizer()
		r.SetAuthFactories(
			func(mode router.AuthMode, guard string) router.MiddlewareFunc {
				switch mode {
				case router.AuthRequired:
					if userLimiter != nil {
						return middleware.AuthRequired(app.JWT(), guard, userLimiter.CheckFallback)
					}
					return middleware.AuthRequired(app.JWT(), guard)
				case router.AuthOptional:
					return middleware.AuthOptional(app.JWT(), guard)
				default:
					return nil
				}
			},
			func(perms []string) router.MiddlewareFunc {
				var failure []func(*router.Context) bool
				if userLimiter != nil {
					failure = append(failure, userLimiter.CheckFallback)
				}
				return middleware.Require(authz, perms, failure...)
			},
		)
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
		c.Set(support.DBKey, app.DB())
		c.Set(support.CacheKey, app.Cache())
		c.Set(support.RedisKey, app.Redis())
		c.Set(support.LoggerKey, app.Logger())
		c.Set(support.ConfigKey, app.Config())
		c.Set(support.AuthorizerKey, app.Authorizer())
		c.Set(support.CookieKey, app.Cookie())
		c.Set(support.ViewKey, app.View())
	})

	registerHealthRoutes(app, r)
	if err := registerAPIDocs(app); err != nil {
		return fmt.Errorf("bootstrap: api docs: %w", err)
	}
	return nil
}

func registerHealthRoutes(app *axon.Application, r *router.Router) {
	// Raw routes: probes bypass session/CSRF/rate limiting/access logging so
	// they are side-effect-free and never throttled (kubelet probes from one
	// node IP can otherwise exhaust the global rate limit).
	r.GET("/healthz", func(c *router.Context) {
		c.Status(200)
	}).Raw()
	r.GET("/readyz", func(c *router.Context) {
		if failures := app.RunProbes(); len(failures) > 0 {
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
	if cfg.App.Timezone != "" {
		if _, err := time.LoadLocation(cfg.App.Timezone); err != nil {
			return fmt.Errorf("bootstrap: invalid app.timezone %q: %w", cfg.App.Timezone, err)
		}
	}
	for _, o := range cfg.Cors.AllowedOrigins {
		if o == "*" && cfg.Cors.AllowCredentials {
			return errors.New("bootstrap: cors.allowed_origins '*' cannot be combined with allow_credentials=true")
		}
	}
	if cfg.App.Env == "production" && cfg.App.Key == "" {
		return errors.New("bootstrap: app.key is required in production")
	}
	if cfg.App.Env == "production" {
		if !cfg.Session.Secure {
			return errors.New("bootstrap: session.secure must be true in production")
		}
		if !cfg.Cookie.Secure {
			return errors.New("bootstrap: cookie.secure must be true in production")
		}
		if cfg.APIDocs.Enabled {
			return errors.New("bootstrap: api_docs.enabled must be false in production (local/dev only)")
		}
	}
	if cfg.Server.MaxBodyBytes < 0 {
		return fmt.Errorf("bootstrap: invalid server.max_body_bytes %d (want >= 0)", cfg.Server.MaxBodyBytes)
	}
	if err := cfg.HttpClient.Validate(); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	if cfg.Server.Port < 0 || cfg.Server.Port > 65535 {
		return fmt.Errorf("bootstrap: invalid server.port %d (want 0..65535)", cfg.Server.Port)
	}
	if err := validateTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		return err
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
	if err := validateAPIDocsConfig(cfg); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	return nil
}

// validateTrustedProxies rejects wildcard and all-address entries so a
// misconfigured proxy range cannot let clients spoof ClientIP / rate-limit
// buckets via X-Forwarded-For.
func validateTrustedProxies(proxies []string) error {
	for _, raw := range proxies {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			return errors.New("bootstrap: server.trusted_proxies contains an empty entry")
		}
		if entry == "*" {
			return errors.New("bootstrap: server.trusted_proxies wildcard \"*\" is not allowed; configure explicit proxy CIDRs")
		}
		if strings.Contains(entry, "/") {
			_, network, err := net.ParseCIDR(entry)
			if err != nil {
				return fmt.Errorf("bootstrap: invalid server.trusted_proxies entry %q: %w", raw, err)
			}
			if ones, _ := network.Mask.Size(); ones == 0 {
				return fmt.Errorf("bootstrap: server.trusted_proxies entry %q trusts all addresses; configure explicit proxy CIDRs", raw)
			}
			continue
		}
		if net.ParseIP(entry) == nil {
			return fmt.Errorf("bootstrap: invalid server.trusted_proxies entry %q (want IP or CIDR)", raw)
		}
	}
	return nil
}

// validateRoutes cross-checks route guards against the JWT registry so a
// .Guard("typo") fails startup with an error instead of panicking inside Build.
func validateRoutes(app *axon.Application) error {
	routes := app.Router().Routes()
	// Fail fast on duplicate method+path registrations or duplicate route
	// names (both would otherwise panic inside gin Build or make URL
	// generation ambiguous at serve time).
	seenPath := make(map[string]bool, len(routes))
	seenName := make(map[string]string, len(routes))
	for _, rt := range routes {
		key := rt.Method + " " + rt.Path
		if seenPath[key] {
			return fmt.Errorf("bootstrap: duplicate route %s %s", rt.Method, rt.Path)
		}
		seenPath[key] = true
		if rt.Name != "" {
			if prev, ok := seenName[rt.Name]; ok {
				return fmt.Errorf("bootstrap: duplicate route name %q (%s and %s)", rt.Name, prev, key)
			}
			seenName[rt.Name] = key
		}
	}
	reg := app.JWT()
	if reg == nil {
		return nil
	}
	known := map[string]bool{}
	for _, name := range reg.Names() {
		known[name] = true
	}
	for _, rt := range routes {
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
	// Resolve the root itself so symlinked public directories still compare
	// correctly against per-file EvalSymlinks results.
	if realRoot, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = realRoot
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
		full, ok := resolveStaticPath(root, rel)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		if fi, err := os.Stat(full); err == nil {
			if fi.IsDir() {
				if idx, iok := resolveStaticPath(root, path.Join(rel, "index.html")); iok {
					if ifi, ierr := os.Stat(idx); ierr == nil && !ifi.IsDir() {
						http.ServeFile(w, r, idx)
						return
					}
				}
			} else {
				http.ServeFile(w, r, full)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// resolveStaticPath maps a cleaned URL-relative path to a real path under root,
// rejecting traversal and symlinks that resolve outside the root.
func resolveStaticPath(root, rel string) (string, bool) {
	full := filepath.Join(root, filepath.FromSlash(rel))
	if !withinStaticRoot(root, full) {
		return "", false
	}
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", false
	}
	if !withinStaticRoot(root, real) {
		return "", false
	}
	return real, true
}

func withinStaticRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}
