// Package assemble constructs the framework's built-in capabilities in
// dependency order. It intentionally uses explicit stage methods rather than
// a dependency-injection container.
package assemble

import (
	"context"
	"time"

	"github.com/yekern/axon"
	bootoptions "github.com/yekern/axon/bootstrap/options"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/event"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/notification"
	"github.com/yekern/axon/tracing"
)

// Defaults records framework-built orchestrators that bootstrap rebinds after
// providers may have injected or overridden their dependencies.
type Defaults struct {
	Dispatcher  *event.Dispatcher
	Notifier    *notification.Notifier
	UserLimiter *middleware.RateLimiter
}

// Result is the value returned by a completed full assembly.
type Result struct {
	Defaults Defaults
}

// Assembler owns one full application assembly run.
type Assembler struct {
	app       *axon.Application
	cfg       *config.Config
	opts      bootoptions.Options
	traceInst *tracing.Instance
	defaults  Defaults
}

// New creates an Assembler for app/config/options/tracing.
func New(app *axon.Application, cfg *config.Config, opts bootoptions.Options, traceInst *tracing.Instance) *Assembler {
	return &Assembler{app: app, cfg: cfg, opts: opts, traceInst: traceInst}
}

// Run constructs built-in capabilities in dependency order - flat
// construction, no service container, no Register/Boot two-phase.
func (a *Assembler) Run() (Result, error) {
	// Bound the startup connectivity check so an unreachable database cannot
	// hang boot indefinitely (driver-level connect timeouts vary).
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := a.setupCipherCookie(); err != nil {
		return Result{}, err
	}
	if err := a.setupDatabaseRedisCache(ctx); err != nil {
		return Result{}, err
	}
	if err := a.setupAuthFilesystem(); err != nil {
		return Result{}, err
	}
	if err := a.setupHTTPQueueEvent(); err != nil {
		return Result{}, err
	}
	if err := a.setupMessaging(); err != nil {
		return Result{}, err
	}
	if err := a.setupRealtime(); err != nil {
		return Result{}, err
	}
	return Result{Defaults: a.defaults}, nil
}
