// Package bootflow orchestrates one Application bootstrap transaction:
// config -> logger/tracing -> runtime activation -> assembly -> providers ->
// seal, including owner-checked failure rollback.
package bootflow

import (
	"fmt"
	"io"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/assemble"
	"github.com/yekern/axon/bootstrap/internal/routerwire"
	"github.com/yekern/axon/bootstrap/internal/runtime"
	bootoptions "github.com/yekern/axon/bootstrap/options"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/tracing"
)

// Profile selects the built-in assembly scope.
type Profile uint8

const (
	ProfileFull Profile = iota
	ProfileMinimal
)

type flow struct {
	opts    bootoptions.Options
	profile Profile
	app     *axon.Application
	cfg     *config.Config

	cleanupCfg    bool
	prevActive    *axon.Application
	bootSucceeded bool

	prevLocal        *time.Location
	prevGinMode      string
	prevGinWriter    io.Writer
	prevGinErrWriter io.Writer
	prevLogger       logger.State
	prevTracing      tracing.State
	prevDBEnv        string
	prevDBStrategy   string
	prevDBNode       int64
	epoch            uint64
	envApplied       bool
	ginRedirected    bool
	loggerInited     bool
	dbChanged        bool
	success          bool
	appLoggerInst    *logger.Instance
	traceInst        *tracing.Instance
}

// Bootstrap runs one full or minimal Application bootstrap transaction.
func Bootstrap(opts bootoptions.Options, profile Profile) (*axon.Application, error) {
	f := &flow{opts: opts, profile: profile}
	return f.run()
}

func (f *flow) run() (*axon.Application, error) {
	unlockBoot := runtime.LockBoot()
	defer unlockBoot()
	f.app = axon.NewApplication(f.opts.Name, f.opts.Version)

	if err := f.loadConfig(); err != nil {
		return nil, err
	}
	defer func() {
		if f.cleanupCfg {
			f.cfg.Close()
		}
	}()
	f.prevActive = runtime.ActivateApplication(f.app)
	defer func() {
		if f.bootSucceeded {
			return
		}
		f.app.Close()
		runtime.RestoreActiveApplication(f.app, f.prevActive)
	}()
	if err := f.configure(); err != nil {
		return nil, err
	}
	if err := f.configureApplication(); err != nil {
		return nil, err
	}

	f.snapshotGlobals()
	defer f.rollbackOrRelease()

	f.envApplied = true
	if err := applyEnv(f.app, f.cfg); err != nil {
		return nil, err
	}
	if err := f.installLogger(); err != nil {
		return nil, err
	}
	f.dbChanged = true
	database.SetIDStrategy(f.cfg.App.IDStrategy)
	database.SetEnv(f.cfg.App.Env)
	if err := database.SetNodeID(f.cfg.App.SnowflakeNode); err != nil {
		return nil, fmt.Errorf("bootstrap: %w", err)
	}

	// Config section TTL timers/watchers stop with the app lifecycle.
	f.app.OnClose(f.app.Config().Close)
	f.cleanupCfg = false

	if f.profile == ProfileMinimal {
		return f.runMinimal()
	}
	return f.runFull()
}

func (f *flow) runMinimal() (*axon.Application, error) {
	if err := assemble.Minimal(f.app, f.cfg, f.opts); err != nil {
		return nil, err
	}
	f.app.SealCore()
	if err := runProviders(f.app, f.opts); err != nil {
		return nil, err
	}
	if err := routerwire.ValidateRoutes(f.app); err != nil {
		return nil, err
	}
	f.app.Seal()
	f.success = true
	f.bootSucceeded = true
	return f.app, nil
}

func (f *flow) runFull() (*axon.Application, error) {
	if err := f.installTracing(); err != nil {
		return nil, err
	}
	if err := routerwire.CreateRouter(f.app, f.traceInst); err != nil {
		return nil, err
	}
	result, err := assemble.New(f.app, f.cfg, f.opts, f.traceInst).Run()
	if err != nil {
		return nil, err
	}
	defaults := result.Defaults

	registerProbes(f.app)
	f.app.SealCore()
	if err := runProviders(f.app, f.opts); err != nil {
		return nil, err
	}
	f.installTracingHooks()
	rebindDefaults(f.app, f.cfg, defaults)

	if err := routerwire.FinalizeRouter(f.app, routerwire.Defaults{UserLimiter: defaults.UserLimiter}); err != nil {
		return nil, err
	}
	if err := routerwire.ValidateRoutes(f.app); err != nil {
		return nil, err
	}
	// Materialize routes during bootstrap so invalid contracts (Raw+Auth,
	// missing auth/perm factories) and gin radix-tree conflicts become startup
	// errors instead of a panic on the first serve request.
	if err := f.app.Router().Build(); err != nil {
		return nil, fmt.Errorf("bootstrap: router: %w", err)
	}
	f.app.Seal()
	f.success = true
	f.bootSucceeded = true
	return f.app, nil
}

func (f *flow) snapshotGlobals() {
	f.prevLocal = time.Local
	f.prevGinMode = gin.Mode()
	f.prevGinWriter, f.prevGinErrWriter = gin.DefaultWriter, gin.DefaultErrorWriter
	f.prevLogger = logger.Snapshot()
	f.prevTracing = tracing.Snapshot()
	f.prevDBEnv = database.CurrentEnv()
	f.prevDBStrategy = database.IDStrategy()
	f.prevDBNode = database.SnowflakeNodeID()
	f.epoch = runtime.ClaimGlobalEpoch()
}

func (f *flow) rollbackOrRelease() {
	if f.success {
		logger.Release(f.prevLogger)
		tracing.Release(f.prevTracing)
		return
	}
	owned := runtime.OwnsGlobalEpoch(f.epoch)
	if owned {
		// Restore tracing before app.Close runs the new provider's shutdown
		// hook: stale shutdown is owner-checked and cannot clobber the old
		// provider once restored.
		tracing.Restore(f.prevTracing)
	}
	f.app.Close()
	if !owned {
		return
	}
	if f.loggerInited {
		if f.appLoggerInst != nil {
			f.appLoggerInst.Sync()
			logger.RemoveInstance(f.appLoggerInst)
		} else {
			logger.Sync()
		}
	}
	if f.ginRedirected {
		if gin.DefaultWriter != f.prevGinWriter {
			gin.DefaultWriter = f.prevGinWriter
		}
		if gin.DefaultErrorWriter != f.prevGinErrWriter {
			gin.DefaultErrorWriter = f.prevGinErrWriter
		}
	}
	if f.envApplied {
		if time.Local != f.prevLocal {
			time.Local = f.prevLocal
		}
		if gin.Mode() != f.prevGinMode {
			gin.SetMode(f.prevGinMode)
		}
	}
	if f.dbChanged {
		if database.IDStrategy() != f.prevDBStrategy {
			database.SetIDStrategy(f.prevDBStrategy)
		}
		if database.CurrentEnv() != f.prevDBEnv {
			database.SetEnv(f.prevDBEnv)
		}
		if database.SnowflakeNodeID() != f.prevDBNode {
			_ = database.SetNodeID(f.prevDBNode)
		}
	}
	if f.loggerInited {
		logger.Restore(f.prevLogger)
	} else {
		logger.Release(f.prevLogger)
	}
}
