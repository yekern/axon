// Package axon is the framework composition root.
package axon

import (
	"sync"

	"go.uber.org/zap"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
	"github.com/yekern/axon/router"
)

// Application is the single composition root and lifecycle manager of an axon
// app. Fields are unexported by design: providers and business code reach
// singletons through the narrow accessors below. Ability-singleton accessors
// (DB/Cache/Redis/JWT/Filesystem/…) live one file per service (app_db.go,
// app_cache.go, …) and are added incrementally alongside each ability's type.
type Application struct {
	mu        sync.RWMutex
	name      string
	version   string
	env       string
	cfg       *config.Config
	logger    *zap.Logger
	router    *router.Router
	container *container.Container
	cmds      []CommandProvider
}

// NewApplication builds the composition root with a fresh container.
func NewApplication(name, version string) *Application {
	return &Application{
		name:      name,
		version:   version,
		env:       "local",
		container: container.New(),
	}
}

// Name returns the app name.
func (a *Application) Name() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.name
}

// Version returns the app version.
func (a *Application) Version() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.version
}

// Env returns the run mode (local|dev|production). Defaults to "local" until
// configuration is loaded.
func (a *Application) Env() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.env
}

// SetEnv stores the run mode (bootstrap derives it from app.env).
func (a *Application) SetEnv(env string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.env = env
}

// Container returns the dependency-injection container.
func (a *Application) Container() *container.Container {
	return a.container
}

// Config returns the strongly typed configuration, or nil before it is loaded
// (bootstrap step 2).
func (a *Application) Config() *config.Config {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg
}

// SetConfig stores the loaded configuration. Called once by bootstrap before
// providers Register/Boot.
func (a *Application) SetConfig(cfg *config.Config) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = cfg
}

// Logger returns the global logger, or nil before Init.
func (a *Application) Logger() *zap.Logger {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.logger
}

// SetLogger stores the initialized logger (bootstrap step 3).
func (a *Application) SetLogger(l *zap.Logger) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.logger = l
}

// Router returns the assembled router, or nil before bootstrap step 6.
func (a *Application) Router() *router.Router {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.router
}

// SetRouter stores the assembled router (bootstrap step 6).
func (a *Application) SetRouter(r *router.Router) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.router = r
}

// Resolve is the composition-root shortcut for typed container resolution.
func (a *Application) Resolve[T any](name string) (T, error) {
	return container.Resolve[T](a.container, name)
}

// SetCommands stores the business cobra command providers (bootstrap step 7).
// The slice is copied so later caller mutation cannot change root state.
func (a *Application) SetCommands(cmds []CommandProvider) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cmds = append([]CommandProvider(nil), cmds...)
}

// Commands returns the business command providers (a defensive copy).
func (a *Application) Commands() []CommandProvider {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return append([]CommandProvider(nil), a.cmds...)
}

// Compile-time guarantee: *Application satisfies the surface providers see.
var _ container.Application = (*Application)(nil)
