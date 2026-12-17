package config

import "github.com/yekern/axon/config/types"

// Public configuration value types are defined in the leaf package
// config/types so internal config packages can share them without importing the
// public facade. Aliases preserve the config.* API and composite literals.

const DefaultScalarJSURL = types.DefaultScalarJSURL

type (
	APIDocsConfig       = types.APIDocsConfig
	AppConfig           = types.AppConfig
	AliyunMailConfig    = types.AliyunMailConfig
	AliyunSmsConfig     = types.AliyunSmsConfig
	CacheConfig         = types.CacheConfig
	CacheDatabaseConfig = types.CacheDatabaseConfig
	CaptchaConfig       = types.CaptchaConfig
	CookieConfig        = types.CookieConfig
	CorsConfig          = types.CorsConfig
	CronConfig          = types.CronConfig
	CsrfConfig          = types.CsrfConfig
	DatabaseConfig      = types.DatabaseConfig
	DatabaseConnection  = types.DatabaseConnection
	HttpClientConfig    = types.HttpClientConfig
	HuaweiSmsConfig     = types.HuaweiSmsConfig
	I18nConfig          = types.I18nConfig
	JWTConfig           = types.JWTConfig
	JWTGuardConfig      = types.JWTGuardConfig
	LogConfig           = types.LogConfig
	LogFileConfig       = types.LogFileConfig
	MailConfig          = types.MailConfig
	NSQConfig           = types.NSQConfig
	QueueConfig         = types.QueueConfig
	QueueDatabaseConfig = types.QueueDatabaseConfig
	RabbitMQConfig      = types.RabbitMQConfig
	RateLimitConfig     = types.RateLimitConfig
	RedisConfig         = types.RedisConfig
	RedisQueueConfig    = types.RedisQueueConfig
	RocketMQConfig      = types.RocketMQConfig
	SMTPMailConfig      = types.SMTPMailConfig
	SendCloudConfig     = types.SendCloudConfig
	ServerConfig        = types.ServerConfig
	SessionConfig       = types.SessionConfig
	SmsConfig           = types.SmsConfig
	StorageConfig       = types.StorageConfig
	StorageDisk         = types.StorageDisk
	TencentMailConfig   = types.TencentMailConfig
	TencentSmsConfig    = types.TencentSmsConfig
	TracingConfig       = types.TracingConfig
	ViteConfig          = types.ViteConfig
	ViewConfig          = types.ViewConfig
	WSConfig            = types.WSConfig
)
