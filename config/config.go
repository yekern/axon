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
	"path/filepath"
	"strings"
	"sync"

	"github.com/joho/godotenv"
	"github.com/spf13/viper"
)

// loadMu serializes config loads because a local .env is temporarily applied
// to the process environment during Load and restored before returning.
var loadMu sync.Mutex

// configSnapshot is the single parsed-source snapshot shared by built-in
// Config decoding and typed Section[T] loading. The main TOML file is read,
// normalized and ${VAR}-expanded once; sections reuse the same raw values and
// cached per-section files under the same precedence contract.
type configSnapshot struct {
	path         string
	exists       bool
	raw          map[string]any // normalized main TOML (placeholders unexpanded)
	expanded     map[string]any // main TOML with ${VAR} expanded for built-ins
	mainSections map[string]any // lowercase top-level section names -> raw values
	dir          string
	sectionFiles map[string]sectionFileSnapshot
}

type sectionFileSnapshot struct {
	raw   map[string]any
	found bool
}

func loadConfigSnapshot(path string) (*configSnapshot, error) {
	explicit := path != ""
	if path == "" {
		path = "config.toml"
	}
	raw, exists, err := readTOMLIfExists(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	if explicit && !exists {
		return nil, fmt.Errorf("config: read %s: %w", path, os.ErrNotExist)
	}
	if exists {
		if err := validateDynamicMapKeys(raw); err != nil {
			return nil, fmt.Errorf("config: read %s: %w", path, err)
		}
	}
	if raw == nil {
		raw = map[string]any{}
	}
	expanded, _ := expandRawStrings(raw).(map[string]any)
	if expanded == nil {
		expanded = map[string]any{}
	}
	mainSections := make(map[string]any, len(raw))
	for k, v := range raw {
		mainSections[strings.ToLower(k)] = v
	}
	return &configSnapshot{
		path:         path,
		exists:       exists,
		raw:          raw,
		expanded:     expanded,
		mainSections: mainSections,
		dir:          filepath.Dir(path),
		sectionFiles: make(map[string]sectionFileSnapshot),
	}, nil
}

func (s *configSnapshot) sectionFile(name string) (map[string]any, bool, error) {
	if s == nil {
		return nil, false, nil
	}
	if cached, ok := s.sectionFiles[name]; ok {
		return cached.raw, cached.found, nil
	}
	raw, found, err := readSectionFile(s.dir, name)
	if err != nil {
		return nil, false, err
	}
	s.sectionFiles[name] = sectionFileSnapshot{raw: raw, found: found}
	return raw, found, nil
}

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
	sections          *sectionStore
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
	// restore the process environment exactly. This preserves the precedence
	// chain (defaults → TOML → .env/process env, existing process vars win)
	// without leaking secrets/config into subsequent Applications or child
	// processes.
	restoreDotEnv := applyDotEnv()
	defer restoreDotEnv()

	v := viper.New()
	defaults(v)
	v.SetEnvPrefix("axon")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	// Default-guard fields are otherwise undiscoverable by AutomaticEnv when
	// the [jwt.guards.default] table is absent/commented (e.g. AXON_JWT_GUARDS_DEFAULT_ALGO).
	for _, field := range []string{"secret", "algo", "issuer", "audience", "ttl", "refresh_ttl"} {
		_ = v.BindEnv("jwt.guards.default." + field)
	}
	// Read, validate and ${VAR}-expand the TOML source once. Built-in Config
	// and registered Section[T] values share this snapshot (and the same
	// precedence: defaults -> TOML -> env, with ${VAR} expanded before env).
	// This keeps file-authored placeholders working for every field type
	// (including time.Duration) while AXON_* values remain byte-for-byte literal.
	snapshot, err := loadConfigSnapshot(path)
	if err != nil {
		return nil, err
	}
	if snapshot.exists {
		if err := v.MergeConfigMap(snapshot.expanded); err != nil {
			return nil, fmt.Errorf("config: read %s: %w", snapshot.path, err)
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg, viper.DecodeHook(decodeHooks())); err != nil {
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
		cfg.sections = newSectionStore(loaded)
	}

	// Record whether log.format/output were explicit, so the production preset
	// can be re-applied (without clobbering explicit values) after a later
	// Options.Configure might change app.env.
	cfg.logFormatExplicit = v.InConfig("log.format") || os.Getenv("AXON_LOG_FORMAT") != ""
	cfg.logOutputExplicit = v.InConfig("log.output") || os.Getenv("AXON_LOG_OUTPUT") != ""
	// The production preset is NOT applied here: bootstrap applies it once,
	// after Options.Configure, against the final app.env.
	return &cfg, nil
}

func applyDotEnv() func() {
	values, err := godotenv.Read(".env")
	if err != nil || len(values) == 0 {
		return func() {}
	}
	var added []string
	for key, value := range values {
		if _, exists := os.LookupEnv(key); exists {
			continue // existing process env wins
		}
		if err := os.Setenv(key, value); err == nil {
			added = append(added, key)
		}
	}
	return func() {
		for _, key := range added {
			_ = os.Unsetenv(key)
		}
	}
}

// ApplyProductionLogPreset re-derives the production logging preset (logger.md:
// json → file with rotation) after Options.Configure may have changed app.env.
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

// validateDynamicMapKeys rejects uppercase/mixed-case keys in Viper-backed
// dynamic maps before Viper can silently lower-case them. Framework contract:
// database.connections.<name>, storage.disks.<name>, jwt.guards.<name> and
// database.connections.<name>.params.<key> are lowercase keys; custom Sections
// preserve their own map keys because they bypass Viper.
func validateDynamicMapKeys(raw map[string]any) error {
	if err := validateNamedMap(raw, []string{"database", "connections"}, "database.connections"); err != nil {
		return err
	}
	if err := validateNamedMap(raw, []string{"storage", "disks"}, "storage.disks"); err != nil {
		return err
	}
	if err := validateNamedMap(raw, []string{"jwt", "guards"}, "jwt.guards"); err != nil {
		return err
	}
	// database.connections.<name>.params is a second-level dynamic map.
	db, ok := lookupFold(raw, "database")
	if !ok {
		return nil
	}
	dbMap, ok := db.(map[string]any)
	if !ok {
		return nil
	}
	conns, ok := lookupFold(dbMap, "connections")
	if !ok {
		return nil
	}
	connMap, ok := conns.(map[string]any)
	if !ok {
		return nil
	}
	for name, rawConn := range connMap {
		cm, ok := rawConn.(map[string]any)
		if !ok {
			continue
		}
		params, ok := lookupFold(cm, "params")
		if !ok {
			continue
		}
		pm, ok := params.(map[string]any)
		if !ok {
			continue
		}
		for key := range pm {
			if !validDynamicMapKey(key) {
				return fmt.Errorf("config: database.connections.%s.params key %q must be lowercase (dynamic map keys are case-sensitive; uppercase/mixed case is rejected instead of silently lowercased)", name, key)
			}
		}
	}
	return nil
}

func validateNamedMap(raw map[string]any, path []string, display string) error {
	cur := raw
	for i, part := range path {
		v, ok := lookupFold(cur, part)
		if !ok {
			return nil
		}
		if i == len(path)-1 {
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			for key := range m {
				if !validDynamicMapKey(key) {
					return fmt.Errorf("config: %s key %q must be lowercase (dynamic map keys are case-sensitive; uppercase/mixed case is rejected instead of silently lowercased)", display, key)
				}
			}
			return nil
		}
		next, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return nil
}

func lookupFold(m map[string]any, key string) (any, bool) {
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

func validDynamicMapKey(k string) bool {
	if k == "" || strings.TrimSpace(k) != k {
		return false
	}
	return strings.ToLower(k) == k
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
	// Non-production restores the dev defaults (console/stdout) for fields not
	// set explicitly, so a Configure that moves env out of production does not
	// leak json/file.
	if !c.logFormatExplicit {
		c.Log.Format = "console"
	}
	if !c.logOutputExplicit {
		c.Log.Output = "stdout"
	}
}
