// Package axon is the framework composition root.
package axon

import (
	"sync"

	"gorm.io/gorm"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
	"github.com/yekern/axon/database"
)

// Application is the single composition root and lifecycle manager of an axon
// app. Fields are unexported by design: providers and business code reach
// singletons through the narrow accessors below. Accessors for types that
// arrive in later tasks (Router/Config/Logger/DB/Cache/Redis/JWT/…) are added
// incrementally alongside those types.
type Application struct {
	mu        sync.RWMutex
	name      string
	version   string
	env       string
	cfg       *config.Config
	container *container.Container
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

// Compile-time guarantee: *Application satisfies the surface providers see.
var _ container.Application = (*Application)(nil)
