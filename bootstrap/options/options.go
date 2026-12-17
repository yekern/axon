// Package options defines the public bootstrap configuration consumed by
// generated projects and internal bootstrap packages.
package options

import (
	goredis "github.com/redis/go-redis/v9"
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
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/notification"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/sms"
	"github.com/yekern/axon/validate"
	"github.com/yekern/axon/view"
	"github.com/yekern/axon/websocket"
)

// Options declares how to assemble the composition root. It is the single
// entrypoint a generated project's bootstrap package returns (mirroring
// Laravel Go's bootstrap.Options): a struct so future fields append without
// breaking existing call sites.
type Options struct {
	Name    string
	Version string
	// ConfigPath is the default TOML path; the --config flag overrides it.
	ConfigPath string
	// ConfigSections are typed business config sections registered by the
	// generated project's config package. They merge Go defaults, config.toml
	// [section], optional <section>.toml, AXON_* env overrides, and runtime
	// Section.Set/SetTemp overrides.
	ConfigSections []config.SectionSpec
	// Providers are business providers that run after the framework built-ins
	// are constructed; they mount routes and override defaults.
	Providers []axon.Provider
	// Commands are business CLI commands registered onto the root command.
	Commands []axon.CommandProvider
	// FilesystemDrivers extend or override the built-in storage drivers
	// (interface injection — no global registry).
	FilesystemDrivers []filesystem.Driver
	// CacheDrivers extend or override the built-in cache backends.
	CacheDrivers []cache.Driver
	// Core construction-time dependency injection (T80b). Providers cannot
	// replace these after framework assembly; supply them here instead.
	Database *database.Manager
	Redis    *goredis.Client
	Cipher   *crypt.Cipher
	Logger   *zap.Logger
	JWT      *auth.GuardRegistry
	// Cache overrides the assembled cache backend entirely (constructed at
	// assembly, so dependents — JWT/authorizer — use this one, not the default).
	Cache cache.CacheInterface
	// Authorizer overrides the default deny-all authorizer.
	Authorizer auth.Authorizer
	// QueueDrivers extend or override the built-in queue backends.
	QueueDrivers []queue.Driver
	// SmsDrivers extend or override the built-in SMS vendors (aliyun/tencent/
	// huawei arrive in T21; log is built in).
	SmsDrivers []sms.Driver
	// MailDrivers extend or override the built-in mail drivers (smtp, aliyun,
	// tencent, sendcloud, log).
	MailDrivers []mail.Driver
	// EventDispatcher overrides the default dispatcher (assembled with a queue
	// bridge to `<app>.events`).
	EventDispatcher *event.Dispatcher
	// Non-core ability injection (T93). These replace the assembled defaults at
	// construction time; Providers cannot replace them during the provider
	// phase (the corresponding app.Set* setters return a migration error).
	Cookie     *cookie.Manager
	Filesystem *filesystem.Filesystem
	HTTPClient *httpclient.Client
	Queue      queue.Queue
	Mailer     mail.Mailer
	SMS        sms.Sender
	I18n       *i18n.Manager
	Captcha    captcha.Captcha
	Session    *session.Manager
	Cron       *cron.Scheduler
	Validator  *validate.Validator
	View       *view.Renderer
	WebSocket  *websocket.Manager
	Notifier   *notification.Notifier
	// Configure runs after TOML + env load and before the built-ins are
	// constructed, allowing code-level config that a flat TOML cannot express —
	// notably the dynamic disk/connection maps (e.g. cfg.Storage.Disks["x"] = …).
	// Values set here take precedence over the file and environment.
	Configure func(cfg *config.Config) error
}
