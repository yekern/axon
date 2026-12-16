// Package config loads the framework configuration: code defaults → TOML file
// → AXON_* environment overrides, decoded into a strongly typed Config
// (framework-overview §6).
//
// The Config tree is split across files by domain: app.go, data.go, http.go,
// auth.go, log.go, storage.go, queue.go, message.go, web.go, i18n.go, cron.go,
// captcha.go, and this file (root Config + Load). defaults.go holds the
// leaf-key SetDefault block.
package config

import (
	"fmt"
	"os"
	"strings"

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

	// Production logging preset (logger.md): json → file with rotation, unless
	// the operator explicitly set format/output in the config file or env.
	if cfg.App.Env == "production" {
		if !v.InConfig("log.format") && os.Getenv("AXON_LOG_FORMAT") == "" {
			cfg.Log.Format = "json"
		}
		if !v.InConfig("log.output") && os.Getenv("AXON_LOG_OUTPUT") == "" {
			cfg.Log.Output = "file"
		}
	}
	return &cfg, nil
}
