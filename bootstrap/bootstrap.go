// Package bootstrap assembles the composition root: config → logger →
// providers → router (core-architecture §3). It also owns the generic
// shutdown-hook and readiness-probe registries used by the serve command.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/assemble"
	"github.com/yekern/axon/bootstrap/internal/configcheck"
	"github.com/yekern/axon/bootstrap/internal/routerwire"
	"github.com/yekern/axon/bootstrap/internal/runtime"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/logger/ginadapter"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/tracing"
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
		if err := assemble.Minimal(app, cfg); err != nil {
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
	result, err := assemble.New(app, cfg, opts, traceInst).Run()
	if err != nil {
		return nil, err
	}
	defaults := result.Defaults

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
	if defaults.Dispatcher != nil && app.EventDispatcher() == defaults.Dispatcher {
		if q := app.Queue(); q != nil {
			defaults.Dispatcher.SetQueue(q, cfg.App.Name+".events")
		}
	}
	if defaults.Notifier != nil && app.Notifier() == defaults.Notifier {
		defaults.Notifier.Rebind(app.Mailer(), app.SMS(), app.WebSocket(), app.Queue())
		defaults.Notifier.SetDefaultDedupStore(app.Cache(), 0)
	}

	// Step 6: finalize the router (auth factories, websocket hub, rate limit,
	// health routes) now that business providers have run.
	if err := routerwire.FinalizeRouter(app, routerwire.Defaults{UserLimiter: defaults.UserLimiter}); err != nil {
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
