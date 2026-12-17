// Package axon is the framework composition root.
package axon

import (
	"fmt"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/captcha"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/cookie"
	"github.com/yekern/axon/cron"
	"github.com/yekern/axon/crypt"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/event"
	"github.com/yekern/axon/factory"
	"github.com/yekern/axon/filesystem"
	"github.com/yekern/axon/httpclient"
	"github.com/yekern/axon/i18n"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/notification"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/seed"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/sms"
	"github.com/yekern/axon/validate"
	"github.com/yekern/axon/view"
	"github.com/yekern/axon/websocket"
)

// Application is the composition root and the single entry point providers and
// business code use to reach framework singletons. Fields are set during
// bootstrap assembly and read-only afterward, so they need no lock.
//
// Each ability singleton is a concrete field (not a resolved container binding):
// bootstrap constructs them in dependency order and calls the matching setter.
// This is the Laravel-for-Go model — flat assembly, no service container.
type Application struct {
	name    string
	version string
	env     string
	cfg     *config.Config
	logger  *zap.Logger
	router  *router.Router

	db         *database.Manager
	cache      cache.CacheInterface
	redis      *goredis.Client
	jwt        *auth.GuardRegistry
	authorizer auth.Authorizer
	filesystem *filesystem.Filesystem
	httpclient *httpclient.Client
	queue      queue.Queue
	events     *event.Dispatcher
	cipher     *crypt.Cipher
	i18n       *i18n.Manager
	cron       *cron.Scheduler
	captcha    captcha.Captcha
	sms        sms.Sender
	mailer     mail.Mailer
	validator  *validate.Validator
	session    *session.Manager
	cookie     *cookie.Manager
	ws         *websocket.Manager
	notifier   *notification.Notifier
	view       *view.Renderer

	// Application-scoped state that previously lived only in package globals.
	location      *time.Location
	idStrategy    string
	snowflakeNode int64
	policies      *auth.PolicyRegistry
	factories     *factory.Registry
	seeders       *seed.Registry
	cryptScope    *crypt.Scope

	lifecycle appLifecycle

	phaseMu sync.Mutex
	phase   appPhase
}

type appPhase uint32

const (
	phaseBoot appPhase = iota
	phaseComponents
	phaseSealed
)

// Seal marks the provider/bootstrap phase complete and freezes dependency
// setters. Bootstrap calls it after providers/finalization finish; serve calls
// it defensively for manually assembled Applications. Repeated calls are safe.
// After Seal, mutation setters return an explicit error and leave the running
// dependency graph unchanged.
func (a *Application) Seal() {
	if a == nil {
		return
	}
	a.phaseMu.Lock()
	a.phase = phaseSealed
	a.phaseMu.Unlock()
}

// SealCore marks framework assembly complete before business Providers run.
// Core dependencies (config/env/logger/router/database/redis/cache/jwt/
// authorizer/cipher and Application scope) can no longer be replaced by
// Providers; callers must inject them via bootstrap.Options at construction.
func (a *Application) SealCore() {
	if a == nil {
		return
	}
	a.phaseMu.Lock()
	if a.phase == phaseBoot {
		a.phase = phaseComponents
	}
	a.phaseMu.Unlock()
}

// setDependency runs apply while checking the sealed phase under one lock so a
// concurrent Seal either wins (setter rejected without mutating) or loses
// (mutation completes before serving reads begin). Rejections are logged as
// well as returned because legacy callers often ignore the error value.
func (a *Application) setDependency(component string, apply func()) error {
	if a == nil {
		return fmt.Errorf("axon: cannot set %s on nil application", component)
	}
	a.phaseMu.Lock()
	if a.phase == phaseSealed {
		a.phaseMu.Unlock()
		err := fmt.Errorf("axon: cannot replace %s after providers completed (serving phase is sealed)", component)
		a.logRejectedSetter(err)
		return err
	}
	apply()
	a.phaseMu.Unlock()
	return nil
}

// setNonCoreDependency reserves non-core ability injection for construction
// time (manual Application setup or bootstrap assembly before SealCore).
// Provider-phase replacement is rejected with an explicit migration error:
// pass the object through bootstrap.Options instead of a Provider setter.
func (a *Application) setNonCoreDependency(component string, apply func()) error {
	if a == nil {
		return fmt.Errorf("axon: cannot set %s on nil application", component)
	}
	a.phaseMu.Lock()
	phase := a.phase
	if phase != phaseBoot {
		a.phaseMu.Unlock()
		where := "during provider phase"
		if phase == phaseSealed {
			where = "after providers completed (serving phase is sealed)"
		}
		err := fmt.Errorf("axon: cannot replace %s %s; inject it via bootstrap.Options at construction time (Provider setter is deprecated)", component, where)
		a.logRejectedSetter(err)
		return err
	}
	apply()
	a.phaseMu.Unlock()
	return nil
}

func (a *Application) setCoreDependency(component string, apply func()) error {
	if a == nil {
		return fmt.Errorf("axon: cannot set %s on nil application", component)
	}
	a.phaseMu.Lock()
	phase := a.phase
	if phase != phaseBoot {
		a.phaseMu.Unlock()
		where := "during provider phase"
		if phase == phaseSealed {
			where = "after providers completed (serving phase is sealed)"
		}
		err := fmt.Errorf("axon: cannot replace core dependency %s %s; inject it via bootstrap.Options at construction time", component, where)
		a.logRejectedSetter(err)
		return err
	}
	apply()
	a.phaseMu.Unlock()
	return nil
}

func (a *Application) logRejectedSetter(err error) {
	if a == nil {
		return
	}
	if a.logger != nil {
		a.logger.Error("application: dependency setter rejected", zap.Error(err))
		return
	}
	logger.L().Error("application: dependency setter rejected", zap.Error(err))
}

// NewApplication builds an empty composition root. Bootstrap fills the ability
// fields via the setters below before the application starts serving.
func NewApplication(name, version string) *Application {
	return &Application{
		name:          name,
		version:       version,
		env:           "local",
		location:      time.Local,
		idStrategy:    "snowflake",
		snowflakeNode: 1,
		policies:      auth.NewScopedPolicyRegistry(),
		factories:     factory.NewScopedRegistry(),
		seeders:       seed.NewScopedRegistry(),
		cryptScope:    crypt.NewScope(nil),
	}
}

// Name returns the app name.
func (a *Application) Name() string { return a.name }

// Version returns the app version.
func (a *Application) Version() string { return a.version }

// Env returns the run mode (local|dev|production).
func (a *Application) Env() string { return a.env }

// SetEnv stores the run mode (bootstrap derives it from app.env).
func (a *Application) SetEnv(env string) error {
	return a.setCoreDependency("env", func() { a.env = env })
}

// Config returns the strongly typed configuration, or nil before it is loaded.
func (a *Application) Config() *config.Config { return a.cfg }

// SetConfig stores the loaded configuration (bootstrap step 2).
func (a *Application) SetConfig(cfg *config.Config) error {
	return a.setCoreDependency("config", func() { a.cfg = cfg })
}

// Logger returns the global logger, or nil before Init.
func (a *Application) Logger() *zap.Logger { return a.logger }

// SetLogger stores the initialized logger (bootstrap step 3). Replacing the
// logger after providers complete is rejected; startup logger selection belongs
// in config/Options.
func (a *Application) SetLogger(l *zap.Logger) error {
	return a.setCoreDependency("logger", func() { a.logger = l })
}

// Router returns the assembled router, or nil before bootstrap step 6.
func (a *Application) Router() *router.Router { return a.router }

// SetRouter stores the assembled router (bootstrap step 6).
func (a *Application) SetRouter(r *router.Router) error {
	return a.setCoreDependency("router", func() { a.router = r })
}

// Provider assembles one piece of the application during bootstrap. Business
// providers mount routes, middleware, and override framework defaults here —
// they run after the framework's built-in singletons are constructed, so they
// can read a.DB(), a.Cache(), etc., and override them via the setters.
type Provider func(app *Application) error
