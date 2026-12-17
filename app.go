// Package axon is the framework composition root.
package axon

import (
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
	"github.com/yekern/axon/filesystem"
	"github.com/yekern/axon/httpclient"
	"github.com/yekern/axon/i18n"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/notification"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/router"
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

	lifecycle appLifecycle
}

// NewApplication builds an empty composition root. Bootstrap fills the ability
// fields via the setters below before the application starts serving.
func NewApplication(name, version string) *Application {
	return &Application{name: name, version: version, env: "local"}
}

// Name returns the app name.
func (a *Application) Name() string { return a.name }

// Version returns the app version.
func (a *Application) Version() string { return a.version }

// Env returns the run mode (local|dev|production).
func (a *Application) Env() string { return a.env }

// SetEnv stores the run mode (bootstrap derives it from app.env).
func (a *Application) SetEnv(env string) { a.env = env }

// Config returns the strongly typed configuration, or nil before it is loaded.
func (a *Application) Config() *config.Config { return a.cfg }

// SetConfig stores the loaded configuration (bootstrap step 2).
func (a *Application) SetConfig(cfg *config.Config) { a.cfg = cfg }

// Logger returns the global logger, or nil before Init.
func (a *Application) Logger() *zap.Logger { return a.logger }

// SetLogger stores the initialized logger (bootstrap step 3).
func (a *Application) SetLogger(l *zap.Logger) { a.logger = l }

// Router returns the assembled router, or nil before bootstrap step 6.
func (a *Application) Router() *router.Router { return a.router }

// SetRouter stores the assembled router (bootstrap step 6).
func (a *Application) SetRouter(r *router.Router) { a.router = r }

// Provider assembles one piece of the application during bootstrap. Business
// providers mount routes, middleware, and override framework defaults here —
// they run after the framework's built-in singletons are constructed, so they
// can read a.DB(), a.Cache(), etc., and override them via the setters.
type Provider func(app *Application) error
