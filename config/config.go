// Package config loads the framework configuration: code defaults → TOML file
// → AXON_* environment overrides, decoded into a strongly typed Config
// (framework-overview §6).
package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config is the root configuration tree. Field names follow the documented
// contract so later abilities can reference them directly.
type Config struct {
	App        AppConfig        `mapstructure:"app"`
	Server     ServerConfig     `mapstructure:"server"`
	Database   DatabaseConfig   `mapstructure:"database"`
	Redis      RedisConfig      `mapstructure:"redis"`
	HttpClient HttpClientConfig `mapstructure:"http_client"`
	Cache      CacheConfig      `mapstructure:"cache"`
	JWT        JWTConfig        `mapstructure:"jwt"`
	Log        LogConfig        `mapstructure:"log"`
	WS         WSConfig         `mapstructure:"ws"`
	Storage    StorageConfig    `mapstructure:"storage"`
	Queue      QueueConfig      `mapstructure:"queue"`
	I18n       I18nConfig       `mapstructure:"i18n"`
	Cron       CronConfig       `mapstructure:"cron"`
	Captcha    CaptchaConfig    `mapstructure:"captcha"`
	Sms        SmsConfig        `mapstructure:"sms"`
	Mail       MailConfig       `mapstructure:"mail"`
	Session    SessionConfig    `mapstructure:"session"`
	View       ViewConfig       `mapstructure:"view"`
	Vite       ViteConfig       `mapstructure:"vite"`
	Tracing    TracingConfig    `mapstructure:"tracing"`
	Csrf       CsrfConfig       `mapstructure:"csrf"`
	Cors       CorsConfig       `mapstructure:"cors"`
	RateLimit  RateLimitConfig  `mapstructure:"ratelimit"`
}

// AppConfig holds app identity and run-mode settings.
type AppConfig struct {
	Name       string `mapstructure:"name"`
	Env        string `mapstructure:"env"`         // local|dev|production
	URL        string `mapstructure:"url"`         // public base URL
	Key        string `mapstructure:"key"`         // encryption key (base64, 32 bytes)
	Timezone   string `mapstructure:"timezone"`    // global timezone; default UTC
	IDStrategy string `mapstructure:"id_strategy"` // snowflake|auto
}

// ServerConfig holds the HTTP server settings.
type ServerConfig struct {
	Host              string   `mapstructure:"host"`
	Port              int      `mapstructure:"port"`
	ReadTimeout       int      `mapstructure:"read_timeout"`
	WriteTimeout      int      `mapstructure:"write_timeout"`
	ReadHeaderTimeout int      `mapstructure:"read_header_timeout"`
	IdleTimeout       int      `mapstructure:"idle_timeout"`
	ShutdownTimeout   int      `mapstructure:"shutdown_timeout"`
	MaxBodyBytes      int64    `mapstructure:"max_body_bytes"`
	TrustedProxies    []string `mapstructure:"trusted_proxies"`
}

// DatabaseConfig holds the default connection name and the named connections.
type DatabaseConfig struct {
	Default     string                        `mapstructure:"default"`
	Connections map[string]DatabaseConnection `mapstructure:"connections"`
}

// DatabaseConnection is a single named data source.
type DatabaseConnection struct {
	Driver          string            `mapstructure:"driver"` // mysql|postgres|sqlite
	Host            string            `mapstructure:"host"`
	Port            int               `mapstructure:"port"`
	Database        string            `mapstructure:"database"`
	Username        string            `mapstructure:"username"`
	Password        string            `mapstructure:"password"`
	Params          map[string]string `mapstructure:"params"`
	MaxOpenConns    int               `mapstructure:"max_open_conns"`
	MaxIdleConns    int               `mapstructure:"max_idle_conns"`
	ConnMaxLifetime int               `mapstructure:"conn_max_lifetime"`
	LogLevel        string            `mapstructure:"log_level"`
}

// RedisConfig holds the Redis connection settings.
type RedisConfig struct {
	Addr     string `mapstructure:"addr"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
	PoolSize int    `mapstructure:"pool_size"`
}

// HttpClientConfig holds the outbound HTTP client settings.
type HttpClientConfig struct {
	Timeout        int    `mapstructure:"timeout"`
	ConnectTimeout int    `mapstructure:"connect_timeout"`
	Retry          int    `mapstructure:"retry"`
	RetryWait      string `mapstructure:"retry_wait"`
	RetryMaxWait   string `mapstructure:"retry_max_wait"`
	MaxIdleConns   int    `mapstructure:"max_idle_conns"`
	MaxIdlePerHost int    `mapstructure:"max_idle_conns_per_host"`
	SkipVerify     bool   `mapstructure:"skip_verify"`
}

// CacheConfig holds the cache backend settings.
type CacheConfig struct {
	Driver     string        `mapstructure:"driver"`      // memory|redis|ristretto
	DefaultTTL time.Duration `mapstructure:"default_ttl"` // parsed from "5m" etc.
}

// JWTConfig holds the JWT signing/validation settings.
type JWTConfig struct {
	Secret     string `mapstructure:"secret"`
	Algo       string `mapstructure:"algo"` // HS256|HS384|HS512
	Issuer     string `mapstructure:"issuer"`
	Audience   string `mapstructure:"audience"`
	TTL        string `mapstructure:"ttl"`
	RefreshTTL string `mapstructure:"refresh_ttl"`
}

// LogConfig holds the logging settings.
type LogConfig struct {
	Level     string        `mapstructure:"level"` // debug|info|warn|error
	Format    string        `mapstructure:"format"` // json|console
	Output    string        `mapstructure:"output"` // stdout|file|both
	GormLevel string        `mapstructure:"gorm_level"`
	SlowSQL   int           `mapstructure:"slow_sql"`
	File      LogFileConfig `mapstructure:"file"`
}

// LogFileConfig holds the rotation settings.
type LogFileConfig struct {
	Path       string `mapstructure:"path"`
	MaxSize    int    `mapstructure:"max_size"`
	MaxAge     int    `mapstructure:"max_age"`
	MaxBackups int    `mapstructure:"max_backups"`
	Daily      bool   `mapstructure:"daily"`
	LocalTime  bool   `mapstructure:"local_time"`
	Compress   bool   `mapstructure:"compress"`
}

// WSConfig holds the WebSocket settings.
type WSConfig struct {
	Path             string `mapstructure:"path"`
	HandshakeTimeout int    `mapstructure:"handshake_timeout"`
	Heartbeat        int    `mapstructure:"heartbeat"`
	BusEnabled       bool   `mapstructure:"bus_enabled"`
}

// StorageConfig holds the default disk name and the named disks.
type StorageConfig struct {
	Default string                 `mapstructure:"default"`
	Disks   map[string]StorageDisk `mapstructure:"disks"`
}

// StorageDisk is a single storage backend.
type StorageDisk struct {
	Driver    string `mapstructure:"driver"` // local|s3|oss|cos|obs|kodo
	Path      string `mapstructure:"path"`
	Endpoint  string `mapstructure:"endpoint"`
	Region    string `mapstructure:"region"`
	Bucket    string `mapstructure:"bucket"`
	AccessKey string `mapstructure:"access_key"`
	SecretKey string `mapstructure:"secret_key"`
	SecretID  string `mapstructure:"secret_id"`
	Domain    string `mapstructure:"domain"`
	UseSSL    bool   `mapstructure:"use_ssl"`
	ACL       string `mapstructure:"acl"`
}

// QueueConfig holds the message-queue backend settings.
type QueueConfig struct {
	Driver      string           `mapstructure:"driver"` // redis|rocketmq|rabbitmq|nsq
	Concurrency int              `mapstructure:"concurrency"`
	RetryMax    int              `mapstructure:"retry_max"`
	Redis       RedisQueueConfig `mapstructure:"redis"`
	RocketMQ    RocketMQConfig   `mapstructure:"rocketmq"`
	RabbitMQ    RabbitMQConfig   `mapstructure:"rabbitmq"`
	NSQ         NSQConfig        `mapstructure:"nsq"`
}

// RedisQueueConfig holds the Redis Streams queue settings.
type RedisQueueConfig struct {
	Stream string `mapstructure:"stream"`
	Group  string `mapstructure:"group"`
}

// RocketMQConfig holds the RocketMQ queue settings.
type RocketMQConfig struct {
	Endpoint      string `mapstructure:"endpoint"`
	AccessKey     string `mapstructure:"access_key"`
	SecretKey     string `mapstructure:"secret_key"`
	ProducerGroup string `mapstructure:"producer_group"`
	ConsumerGroup string `mapstructure:"consumer_group"`
}

// RabbitMQConfig holds the RabbitMQ queue settings.
type RabbitMQConfig struct {
	URL      string `mapstructure:"url"`
	Exchange string `mapstructure:"exchange"`
}

// NSQConfig holds the NSQ queue settings.
type NSQConfig struct {
	NSQD    []string `mapstructure:"nsqd"`
	Lookupd []string `mapstructure:"lookupd"`
}

// I18nConfig holds the localization settings.
type I18nConfig struct {
	Default   string   `mapstructure:"default"`
	Languages []string `mapstructure:"languages"`
	Dir       string   `mapstructure:"dir"`
}

// CronConfig holds the scheduler settings.
type CronConfig struct {
	Enabled  bool   `mapstructure:"enabled"`
	Timezone string `mapstructure:"timezone"` // empty follows app.timezone
	LockTTL  int    `mapstructure:"lock_ttl"`
}

// CaptchaConfig holds the captcha settings.
type CaptchaConfig struct {
	Mode         string `mapstructure:"mode"` // image|behavior
	Type         string `mapstructure:"type"` // digit|char|math|audio
	Length       int    `mapstructure:"length"`
	Width        int    `mapstructure:"width"`
	Height       int    `mapstructure:"height"`
	BehaviorType string `mapstructure:"behavior_type"` // slide|drag|click|rotate
	Tolerance    int    `mapstructure:"tolerance"`
	TTL          int    `mapstructure:"ttl"`
}

// SmsConfig holds the SMS driver settings.
type SmsConfig struct {
	Driver      string          `mapstructure:"driver"` // aliyun|tencent|huawei|log
	DefaultSign string          `mapstructure:"default_sign"`
	Aliyun      AliyunSmsConfig `mapstructure:"aliyun"`
	Tencent     TencentSmsConfig `mapstructure:"tencent"`
	Huawei      HuaweiSmsConfig `mapstructure:"huawei"`
}

// AliyunSmsConfig holds the Aliyun SMS settings.
type AliyunSmsConfig struct {
	AccessKeyID  string `mapstructure:"access_key_id"`
	AccessSecret string `mapstructure:"access_secret"`
	Endpoint     string `mapstructure:"endpoint"`
	SignName     string `mapstructure:"sign_name"`
}

// TencentSmsConfig holds the Tencent SMS settings.
type TencentSmsConfig struct {
	SecretID  string `mapstructure:"secret_id"`
	SecretKey string `mapstructure:"secret_key"`
	Region    string `mapstructure:"region"`
	SdkAppID  string `mapstructure:"sdk_app_id"`
	SignName  string `mapstructure:"sign_name"`
}

// HuaweiSmsConfig holds the Huawei SMS settings.
type HuaweiSmsConfig struct {
	AccessKey string `mapstructure:"access_key"`
	SecretKey string `mapstructure:"secret_key"`
	Region    string `mapstructure:"region"`
	Endpoint  string `mapstructure:"endpoint"`
	SignID    string `mapstructure:"sign_id"`
	Sender    string `mapstructure:"sender"`
}

// MailConfig holds the mail driver settings.
type MailConfig struct {
	Driver    string            `mapstructure:"driver"` // smtp|aliyun|tencent|sendcloud|log
	From      string            `mapstructure:"from"`
	SMTP      SMTPMailConfig    `mapstructure:"smtp"`
	Aliyun    AliyunMailConfig  `mapstructure:"aliyun"`
	Tencent   TencentMailConfig `mapstructure:"tencent"`
	SendCloud SendCloudConfig   `mapstructure:"sendcloud"`
}

// SMTPMailConfig holds the SMTP mail settings.
type SMTPMailConfig struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	SSL      bool   `mapstructure:"ssl"`
}

// AliyunMailConfig holds the Aliyun DirectMail settings.
type AliyunMailConfig struct {
	AccessKeyID  string `mapstructure:"access_key_id"`
	AccessSecret string `mapstructure:"access_secret"`
	Endpoint     string `mapstructure:"endpoint"`
	AccountName  string `mapstructure:"account_name"`
}

// TencentMailConfig holds the Tencent SES settings.
type TencentMailConfig struct {
	SecretID  string `mapstructure:"secret_id"`
	SecretKey string `mapstructure:"secret_key"`
	Region    string `mapstructure:"region"`
	FromEmail string `mapstructure:"from_email"`
}

// SendCloudConfig holds the SendCloud mail settings.
type SendCloudConfig struct {
	APIUser string `mapstructure:"api_user"`
	APIKey  string `mapstructure:"api_key"`
	From    string `mapstructure:"from"`
}

// SessionConfig holds the server-side session settings.
type SessionConfig struct {
	CookieName string `mapstructure:"cookie_name"`
	TTL        int    `mapstructure:"ttl"`
	HttpOnly   bool   `mapstructure:"http_only"`
	Secure     bool   `mapstructure:"secure"`
	SameSite   string `mapstructure:"same_site"` // lax|strict|none
	Domain     string `mapstructure:"domain"`
	Path       string `mapstructure:"path"`
}

// CsrfConfig holds the CSRF middleware settings.
type CsrfConfig struct {
	Enabled     bool     `mapstructure:"enabled"`
	HeaderName  string   `mapstructure:"header_name"`
	FieldName   string   `mapstructure:"field_name"`
	SafeMethods []string `mapstructure:"safe_methods"`
}

// ViewConfig holds the template rendering settings.
type ViewConfig struct {
	Dir string `mapstructure:"dir"`
}

// ViteConfig holds the Vite asset-pipeline settings.
type ViteConfig struct {
	Enabled   bool   `mapstructure:"enabled"`
	PublicDir string `mapstructure:"public_dir"`
	BuildDir  string `mapstructure:"build_dir"`
	HotFile   string `mapstructure:"hot_file"`
}

// TracingConfig holds the OpenTelemetry settings.
type TracingConfig struct {
	Enabled     bool    `mapstructure:"enabled"`
	Endpoint    string  `mapstructure:"endpoint"`
	ServiceName string  `mapstructure:"service_name"`
	SampleRatio float64 `mapstructure:"sample_ratio"`
}

// CorsConfig holds the CORS middleware settings.
type CorsConfig struct {
	AllowedOrigins   []string `mapstructure:"allowed_origins"`
	AllowedMethods   []string `mapstructure:"allowed_methods"`
	AllowedHeaders   []string `mapstructure:"allowed_headers"`
	ExposedHeaders   []string `mapstructure:"exposed_headers"`
	AllowCredentials bool     `mapstructure:"allow_credentials"`
	MaxAge           int      `mapstructure:"max_age"`
}

// RateLimitConfig holds the rate-limit middleware settings.
type RateLimitConfig struct {
	Enabled    bool   `mapstructure:"enabled"`
	Driver     string `mapstructure:"driver"` // memory|redis
	Requests   int    `mapstructure:"requests"`
	Window     string `mapstructure:"window"`
	KeyBy      string `mapstructure:"key_by"` // ip|user|ip+user
	TrustProxy bool   `mapstructure:"trust_proxy"`
}

// Load builds the configuration from code defaults → a TOML file → AXON_*
// environment overrides, then decodes into a Config.
//
// If path is empty it reads "./config.toml" and tolerates its absence
// (defaults + env still apply). A non-empty path must exist and parse.
func Load(path string) (*Config, error) {
	v := viper.New()
	defaults(v)
	v.SetEnvPrefix("axon")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	explicit := path != ""
	if path == "" {
		path = "config.toml"
	}
	// SetConfigType after SetConfigFile: SetConfigFile resets the type, and we
	// force TOML regardless of the file extension (format is fixed TOML, Q-6).
	v.SetConfigFile(path)
	v.SetConfigType("toml")

	if err := v.ReadInConfig(); err != nil {
		// A missing default config.toml is tolerated (defaults + env still
		// apply); an explicit path, or any parse error, is not.
		if explicit || !os.IsNotExist(err) {
			return nil, fmt.Errorf("config: read %s: %w", path, err)
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("config: decode: %w", err)
	}
	return &cfg, nil
}

// defaults registers the built-in default for every leaf key via viper's
// SetDefault. Every leaf is registered (even empty ones) so that AXON_* env
// overrides are discoverable by Unmarshal.
func defaults(v *viper.Viper) {
	// app
	v.SetDefault("app.name", "axon")
	v.SetDefault("app.env", "local")
	v.SetDefault("app.url", "")
	v.SetDefault("app.key", "")
	v.SetDefault("app.timezone", "UTC")
	v.SetDefault("app.id_strategy", "snowflake")

	// server
	v.SetDefault("server.host", "0.0.0.0")
	v.SetDefault("server.port", 8080)
	v.SetDefault("server.read_timeout", 10)
	v.SetDefault("server.write_timeout", 10)
	v.SetDefault("server.read_header_timeout", 5)
	v.SetDefault("server.idle_timeout", 60)
	v.SetDefault("server.shutdown_timeout", 10)
	v.SetDefault("server.max_body_bytes", 8388608)
	v.SetDefault("server.trusted_proxies", []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"})

	// database (per-connection defaults are applied by the database provider)
	v.SetDefault("database.default", "main")

	// redis
	v.SetDefault("redis.addr", "127.0.0.1:6379")
	v.SetDefault("redis.password", "")
	v.SetDefault("redis.db", 0)
	v.SetDefault("redis.pool_size", 100)

	// http_client
	v.SetDefault("http_client.timeout", 10)
	v.SetDefault("http_client.connect_timeout", 3)
	v.SetDefault("http_client.retry", 2)
	v.SetDefault("http_client.retry_wait", "200ms")
	v.SetDefault("http_client.retry_max_wait", "2s")
	v.SetDefault("http_client.max_idle_conns", 100)
	v.SetDefault("http_client.max_idle_conns_per_host", 10)
	v.SetDefault("http_client.skip_verify", false)

	// cache
	v.SetDefault("cache.driver", "memory")
	v.SetDefault("cache.default_ttl", "5m")

	// jwt
	v.SetDefault("jwt.secret", "")
	v.SetDefault("jwt.algo", "HS256")
	v.SetDefault("jwt.issuer", "axon")
	v.SetDefault("jwt.audience", "axon-app")
	v.SetDefault("jwt.ttl", "2h")
	v.SetDefault("jwt.refresh_ttl", "720h")

	// log
	v.SetDefault("log.level", "info")
	v.SetDefault("log.format", "console")
	v.SetDefault("log.output", "stdout")
	v.SetDefault("log.gorm_level", "warn")
	v.SetDefault("log.slow_sql", 200)
	v.SetDefault("log.file.path", "./storage/logs/app.log")
	v.SetDefault("log.file.max_size", 100)
	v.SetDefault("log.file.max_age", 30)
	v.SetDefault("log.file.max_backups", 30)
	v.SetDefault("log.file.daily", true)
	v.SetDefault("log.file.local_time", true)
	v.SetDefault("log.file.compress", true)

	// ws
	v.SetDefault("ws.path", "/ws")
	v.SetDefault("ws.handshake_timeout", 10)
	v.SetDefault("ws.heartbeat", 30)
	v.SetDefault("ws.bus_enabled", true)

	// storage
	v.SetDefault("storage.default", "local")

	// queue
	v.SetDefault("queue.driver", "redis")
	v.SetDefault("queue.concurrency", 10)
	v.SetDefault("queue.retry_max", 3)
	v.SetDefault("queue.redis.stream", "events")
	v.SetDefault("queue.redis.group", "app-consumer")

	// i18n
	v.SetDefault("i18n.default", "zh")
	v.SetDefault("i18n.languages", []string{"zh", "en"})
	v.SetDefault("i18n.dir", "./locales")

	// cron
	v.SetDefault("cron.enabled", true)
	v.SetDefault("cron.timezone", "")
	v.SetDefault("cron.lock_ttl", 60)

	// captcha
	v.SetDefault("captcha.mode", "image")
	v.SetDefault("captcha.type", "digit")
	v.SetDefault("captcha.length", 4)
	v.SetDefault("captcha.width", 120)
	v.SetDefault("captcha.height", 40)
	v.SetDefault("captcha.behavior_type", "slide")
	v.SetDefault("captcha.tolerance", 5)
	v.SetDefault("captcha.ttl", 120)

	// sms
	v.SetDefault("sms.driver", "log")
	v.SetDefault("sms.default_sign", "")

	// mail
	v.SetDefault("mail.driver", "log")
	v.SetDefault("mail.from", "")

	// view
	v.SetDefault("view.dir", "./views")

	// vite
	v.SetDefault("vite.enabled", false)
	v.SetDefault("vite.public_dir", "./public")
	v.SetDefault("vite.build_dir", "build")
	v.SetDefault("vite.hot_file", "hot")

	// tracing
	v.SetDefault("tracing.enabled", false)
	v.SetDefault("tracing.endpoint", "localhost:4317")
	v.SetDefault("tracing.service_name", "")
	v.SetDefault("tracing.sample_ratio", 0.1)

	// session
	v.SetDefault("session.cookie_name", "axon_session")
	v.SetDefault("session.ttl", 7200)
	v.SetDefault("session.http_only", true)
	v.SetDefault("session.secure", false)
	v.SetDefault("session.same_site", "lax")
	v.SetDefault("session.domain", "")
	v.SetDefault("session.path", "/")

	// csrf
	v.SetDefault("csrf.enabled", true)
	v.SetDefault("csrf.header_name", "X-CSRF-Token")
	v.SetDefault("csrf.field_name", "_csrf")
	v.SetDefault("csrf.safe_methods", []string{"GET", "HEAD", "OPTIONS", "TRACE"})

	// cors
	v.SetDefault("cors.allowed_origins", []string{})
	v.SetDefault("cors.allowed_methods", []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"})
	v.SetDefault("cors.allowed_headers", []string{"Authorization", "Content-Type"})
	v.SetDefault("cors.exposed_headers", []string{})
	v.SetDefault("cors.allow_credentials", false)
	v.SetDefault("cors.max_age", 3600)

	// ratelimit
	v.SetDefault("ratelimit.enabled", true)
	v.SetDefault("ratelimit.driver", "memory")
	v.SetDefault("ratelimit.requests", 100)
	v.SetDefault("ratelimit.window", "1m")
	v.SetDefault("ratelimit.key_by", "ip")
	v.SetDefault("ratelimit.trust_proxy", true)
}
