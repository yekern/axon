// Package config loads the framework configuration: code defaults → TOML file
// → AXON_* environment overrides, decoded into a strongly typed Config
// (framework-overview §6).
package config

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/spf13/viper"

	configdefaults "github.com/yekern/axon/config/internal/defaults"
	configload "github.com/yekern/axon/config/internal/load"
	configsections "github.com/yekern/axon/config/internal/sections"
)

// loadMu serializes config loads because a local .env is temporarily applied
// to the process environment during Load and restored before returning.
var loadMu sync.Mutex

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
	Cookie     CookieConfig     `mapstructure:"cookie"`
	View       ViewConfig       `mapstructure:"view"`
	Vite       ViteConfig       `mapstructure:"vite"`
	Tracing    TracingConfig    `mapstructure:"tracing"`
	Csrf       CsrfConfig       `mapstructure:"csrf"`
	Cors       CorsConfig       `mapstructure:"cors"`
	RateLimit  RateLimitConfig  `mapstructure:"ratelimit"`
	APIDocs    APIDocsConfig    `mapstructure:"api_docs"`

	// unexported: whether log.format/output were set explicitly in the file or
	// env, recorded at Load so bootstrap can re-apply the production preset
	// after Options.Configure may have changed app.env.
	logFormatExplicit bool
	logOutputExplicit bool
	sections          *configsections.Store
}

// Load builds the configuration from code defaults → a TOML file → AXON_*
// environment overrides, then decodes into a Config.
//
// If path is empty it reads "./config.toml" and tolerates its absence
// (defaults + env still apply). A non-empty path must exist and parse.
func Load(path string, opts ...LoadOption) (*Config, error) {
	loadMu.Lock()
	defer loadMu.Unlock()
	loadOpts := loadOptions{}
	for _, opt := range opts {
		if opt != nil {
			opt(&loadOpts)
		}
	}
	// Apply a local .env (if present) only for the duration of this Load, then
	// restore the process environment exactly.
	restoreDotEnv := configload.ApplyDotEnv()
	defer restoreDotEnv()

	v := viper.New()
	configdefaults.Register(v)
	v.SetEnvPrefix("axon")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	for _, field := range []string{"secret", "algo", "issuer", "audience", "ttl", "refresh_ttl"} {
		_ = v.BindEnv("jwt.guards.default." + field)
	}
	snapshot, err := configload.ReadSnapshot(path)
	if err != nil {
		return nil, err
	}
	if snapshot.Exists {
		if err := v.MergeConfigMap(snapshot.Expanded); err != nil {
			return nil, fmt.Errorf("config: read %s: %w", snapshot.Path, err)
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg, viper.DecodeHook(configload.DecodeHooks())); err != nil {
		return nil, fmt.Errorf("config: decode: %w", err)
	}
	if err := cfg.HttpClient.Validate(); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	loaded, err := loadSectionsFromSnapshot(snapshot, loadOpts.sections)
	if err != nil {
		return nil, err
	}
	if len(loadOpts.sections) > 0 {
		cfg.sections = configsections.NewStore(loaded)
	}

	cfg.logFormatExplicit = v.InConfig("log.format") || os.Getenv("AXON_LOG_FORMAT") != ""
	cfg.logOutputExplicit = v.InConfig("log.output") || os.Getenv("AXON_LOG_OUTPUT") != ""
	return &cfg, nil
}

// ApplyProductionLogPreset re-derives the production logging preset
// (json → rotating file) after Options.Configure may have changed app.env.
// Explicitly set format/output are never overwritten.
func (c *Config) ApplyProductionLogPreset() {
	c.applyProductionLogPreset()
}

// MarkLogExplicit records that format/output were set outside the file/env
// (e.g. by Options.Configure), so the production preset must not clobber them.
func (c *Config) MarkLogExplicit(format, output bool) {
	c.logFormatExplicit = c.logFormatExplicit || format
	c.logOutputExplicit = c.logOutputExplicit || output
}

func (c *Config) applyProductionLogPreset() {
	if c.App.Env == "production" {
		if !c.logFormatExplicit {
			c.Log.Format = "json"
		}
		if !c.logOutputExplicit {
			c.Log.Output = "file"
		}
		return
	}
	if !c.logFormatExplicit {
		c.Log.Format = "console"
	}
	if !c.logOutputExplicit {
		c.Log.Output = "stdout"
	}
}
