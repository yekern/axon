// Package axon is the framework composition root.
package axon

import (
	"sync"

	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/router"
)

// Application is the single composition root and lifecycle manager of an axon
// app. Fields are unexported by design: providers and business code reach
// singletons through the narrow accessors below. Accessors for types that
// arrive in later tasks (HTTPClient/…) are added incrementally alongside
// those types.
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

// Database returns the multi-connection manager, or nil before the database
// provider has booted.
func (a *Application) Database() *database.Manager {
	m, err := container.Resolve[*database.Manager](a.container, "database")
	if err != nil {
		return nil
	}
	return m
}

// DB returns the default gorm connection, or the named one when given.
func (a *Application) DB(name ...string) *gorm.DB {
	if m := a.Database(); m != nil {
		return m.DB(name...)
	}
	return nil
}

// Cache returns the shared cache, or nil before the cache provider has booted.
func (a *Application) Cache() cache.CacheInterface {
	c, err := container.Resolve[cache.CacheInterface](a.container, "cache")
	if err != nil {
		return nil
	}
	return c
}

// Redis returns the shared go-redis client, or nil before the redis provider
// has booted.
func (a *Application) Redis() *goredis.Client {
	c, err := container.Resolve[*goredis.Client](a.container, "redis")
	if err != nil {
		return nil
	}
	return c
}

// JWT returns the multi-guard JWT registry, or nil before the auth provider
// has booted.
func (a *Application) JWT() *auth.GuardRegistry {
	j, err := container.Resolve[*auth.GuardRegistry](a.container, "jwt")
	if err != nil {
		return nil
	}
	return j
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
