package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yekern/axon/config"
)

func TestLoadTOML(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	content := `
[app]
name = "demo"
env = "production"
url = "https://api.example.com"
timezone = "Asia/Shanghai"
id_strategy = "auto"

[server]
host = "127.0.0.1"
port = 9090
max_body_bytes = 1048576
trusted_proxies = ["10.0.0.0/8", "127.0.0.1"]

[database]
default = "main"

[database.connections.main]
driver = "mysql"
host = "db.local"
port = 3306
database = "app"
username = "root"
password = "secret"
max_open_conns = 50

[database.connections.main.params]
charset = "utf8mb4"

[redis]
addr = "127.0.0.1:6380"
db = 1

[cache]
driver = "redis"
default_ttl = "10m"

[jwt.guards.default]
algo = "HS512"
ttl = "1h"

[log]
level = "debug"
slow_sql = 500

[log.file]
path = "./logs/app.log"
max_size = 200
compress = false

[storage]
default = "s3"

[storage.disks.s3]
driver = "s3"
bucket = "my-bucket"
region = "us-east-1"
use_ssl = true

[queue]
driver = "redis"
concurrency = 5

[queue.redis]
stream = "events"
group = "workers"

[i18n]
default = "en"
languages = ["en", "zh"]

[captcha]
type = "char"
length = 6

[session]
cookie_name = "sid"
ttl = 3600
`
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := config.Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.App.Name != "demo" || cfg.App.Env != "production" || cfg.App.IDStrategy != "auto" {
		t.Fatalf("app = %+v", cfg.App)
	}
	if cfg.Server.Port != 9090 || cfg.Server.MaxBodyBytes != 1048576 {
		t.Fatalf("server = %+v", cfg.Server)
	}
	if len(cfg.Server.TrustedProxies) != 2 || cfg.Server.TrustedProxies[0] != "10.0.0.0/8" {
		t.Fatalf("trusted_proxies = %v", cfg.Server.TrustedProxies)
	}
	if cfg.Database.Default != "main" {
		t.Fatalf("database.default = %q", cfg.Database.Default)
	}
	main, ok := cfg.Database.Connections["main"]
	if !ok || main.Driver != "mysql" || main.Host != "db.local" {
		t.Fatalf("connections.main = %+v", main)
	}
	if main.Params["charset"] != "utf8mb4" {
		t.Fatalf("params = %v", main.Params)
	}
	if cfg.Redis.Addr != "127.0.0.1:6380" || cfg.Redis.DB != 1 {
		t.Fatalf("redis = %+v", cfg.Redis)
	}
	if cfg.Cache.Driver != "redis" || cfg.Cache.DefaultTTL != 10*time.Minute {
		t.Fatalf("cache = %+v", cfg.Cache)
	}
	if cfg.JWT.Guards["default"].Algo != "HS512" || cfg.JWT.Guards["default"].TTL != "1h" {
		t.Fatalf("jwt = %+v", cfg.JWT)
	}
	if cfg.Log.Level != "debug" || cfg.Log.File.Path != "./logs/app.log" || cfg.Log.File.Compress {
		t.Fatalf("log = %+v", cfg.Log)
	}
	if cfg.Storage.Default != "s3" || cfg.Storage.Disks["s3"].Bucket != "my-bucket" {
		t.Fatalf("storage = %+v", cfg.Storage)
	}
	if cfg.Queue.Concurrency != 5 || cfg.Queue.Redis.Stream != "events" || cfg.Queue.Redis.Group != "workers" {
		t.Fatalf("queue = %+v", cfg.Queue)
	}
	if cfg.I18n.Default != "en" || len(cfg.I18n.Languages) != 2 {
		t.Fatalf("i18n = %+v", cfg.I18n)
	}
	if cfg.Captcha.Type != "char" || cfg.Captcha.Length != 6 {
		t.Fatalf("captcha = %+v", cfg.Captcha)
	}
	if cfg.Session.CookieName != "sid" || cfg.Session.TTL != 3600 {
		t.Fatalf("session = %+v", cfg.Session)
	}
}

func TestEnvOverride(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(p, []byte("[app]\nenv = \"dev\"\n[server]\nport = 9000\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	t.Setenv("AXON_APP_ENV", "production")
	t.Setenv("AXON_SERVER_PORT", "9999")
	t.Setenv("AXON_LOG_LEVEL", "debug") // no config entry; overrides the default

	cfg, err := config.Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.App.Env != "production" {
		t.Fatalf("app.env = %q, want production (env > file)", cfg.App.Env)
	}
	if cfg.Server.Port != 9999 {
		t.Fatalf("server.port = %d, want 9999 (env > file)", cfg.Server.Port)
	}
	if cfg.Log.Level != "debug" {
		t.Fatalf("log.level = %q, want debug (env > default)", cfg.Log.Level)
	}
}

func TestDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("Load with no config file: %v", err)
	}
	if cfg.App.Name != "axon" || cfg.App.Env != "local" || cfg.App.Timezone != "UTC" || cfg.App.IDStrategy != "snowflake" {
		t.Fatalf("app defaults = %+v", cfg.App)
	}
	if cfg.Server.Port != 8080 || cfg.Server.MaxBodyBytes != 8388608 {
		t.Fatalf("server defaults = %+v", cfg.Server)
	}
	if cfg.Cache.Driver != "memory" || cfg.Cache.DefaultTTL != 5*time.Minute {
		t.Fatalf("cache defaults = %+v", cfg.Cache)
	}
	if cfg.JWT.Default != "default" {
		t.Fatalf("jwt defaults = %+v", cfg.JWT)
	}
	if cfg.Log.Level != "info" || cfg.Log.File.Path != "./storage/logs/app.log" {
		t.Fatalf("log defaults = %+v", cfg.Log)
	}
	if cfg.Cookie.Path != "/" || !cfg.Cookie.HttpOnly || cfg.Cookie.Secure || cfg.Cookie.SameSite != "lax" || cfg.Cookie.MaxAge != 0 {
		t.Fatalf("cookie defaults = %+v", cfg.Cookie)
	}
	// storage: default local disk must materialize from SetDefault map keys
	// (the storage provider depends on it) with path = URL prefix /storage.
	if cfg.Storage.Default != "local" {
		t.Fatalf("storage defaults = %+v", cfg.Storage)
	}
	ld, ok := cfg.Storage.Disks["local"]
	if !ok || ld.Driver != "local" || ld.Path != "/storage" {
		t.Fatalf("storage.disks.local = %+v (ok=%v)", ld, ok)
	}

	// partial override keeps the other defaults (shallow merge)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[app]\nenv = \"dev\"\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg2, err := config.Load("")
	if err != nil {
		t.Fatalf("Load after write: %v", err)
	}
	if cfg2.App.Env != "dev" {
		t.Fatalf("app.env = %q, want dev", cfg2.App.Env)
	}
	if cfg2.Server.Port != 8080 {
		t.Fatalf("server.port = %d, want 8080 (default preserved)", cfg2.Server.Port)
	}
}

func TestRejectOtherFormat(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(p, []byte("{\"app\": {\"name\": \"x\"}}\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := config.Load(p); err == nil {
		t.Fatal("expected error for non-TOML content")
	}
}

func TestRejectNonTomlExtension(t *testing.T) {
	// Format is fixed TOML regardless of extension (SetConfigType forces it):
	// a valid JSON file named config.json must still be rejected.
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, []byte("{\"app\": {\"name\": \"x\"}}\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := config.Load(p); err == nil {
		t.Fatal("expected error for non-.toml extension")
	}
}

func TestConfigPath(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "custom.toml")
	if err := os.WriteFile(p, []byte("[app]\nname = \"custom\"\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := config.Load(p)
	if err != nil {
		t.Fatalf("Load(custom path): %v", err)
	}
	if cfg.App.Name != "custom" {
		t.Fatalf("app.name = %q, want custom", cfg.App.Name)
	}

	// a missing explicit path is an error
	if _, err := config.Load(filepath.Join(dir, "missing.toml")); err == nil {
		t.Fatal("expected error for missing explicit config path")
	}
}

func TestProductionLogPreset(t *testing.T) {
	// production, no explicit → json/file
	cfg := &config.Config{App: config.AppConfig{Env: "production"}}
	cfg.ApplyProductionLogPreset()
	if cfg.Log.Format != "json" || cfg.Log.Output != "file" {
		t.Fatalf("prod preset = %q/%q, want json/file", cfg.Log.Format, cfg.Log.Output)
	}

	// production, explicit format → kept
	cfg2 := &config.Config{App: config.AppConfig{Env: "production"}}
	cfg2.Log.Format = "console"
	cfg2.MarkLogExplicit(true, false)
	cfg2.ApplyProductionLogPreset()
	if cfg2.Log.Format != "console" {
		t.Fatalf("explicit format = %q, want console", cfg2.Log.Format)
	}

	// non-production restores dev defaults (no leaked json/file)
	cfg3 := &config.Config{App: config.AppConfig{Env: "local"}}
	cfg3.Log.Format = "json"
	cfg3.Log.Output = "file"
	cfg3.ApplyProductionLogPreset()
	if cfg3.Log.Format != "console" || cfg3.Log.Output != "stdout" {
		t.Fatalf("dev restore = %q/%q, want console/stdout", cfg3.Log.Format, cfg3.Log.Output)
	}
}

func TestLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("AXON_APP_KEY=base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[app]\nname = \"fromtoml\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Unsetenv("AXON_APP_KEY") })

	cfg, err := config.Load("config.toml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.App.Key == "" {
		t.Fatal("app.key not loaded from .env")
	}
	if cfg.App.Name != "fromtoml" {
		t.Fatalf("name = %q, want fromtoml (TOML must still load)", cfg.App.Name)
	}
}

func TestLoadDotEnvDoesNotPolluteProcessEnv(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if old, ok := os.LookupEnv("AXON_APP_NAME"); ok {
		t.Cleanup(func() { _ = os.Setenv("AXON_APP_NAME", old) })
	} else {
		t.Cleanup(func() { _ = os.Unsetenv("AXON_APP_NAME") })
	}
	_ = os.Unsetenv("AXON_APP_NAME")

	writeEnv := func(value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("AXON_APP_NAME="+value+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeEnv("from-dotenv")
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("Load .env: %v", err)
	}
	if cfg.App.Name != "from-dotenv" {
		t.Fatalf("app.name = %q, want from-dotenv", cfg.App.Name)
	}
	if _, exists := os.LookupEnv("AXON_APP_NAME"); exists {
		t.Fatal(".env value leaked into the process environment")
	}

	// A subsequent Load in the same process must not inherit the previous
	// .env value; a new .env applies only to its own Load.
	writeEnv("second-dotenv")
	cfg, err = config.Load("")
	if err != nil {
		t.Fatalf("second Load .env: %v", err)
	}
	if cfg.App.Name != "second-dotenv" {
		t.Fatalf("second app.name = %q, want second-dotenv", cfg.App.Name)
	}
	if _, exists := os.LookupEnv("AXON_APP_NAME"); exists {
		t.Fatal("second .env value leaked into the process environment")
	}

	// Existing process env still wins and is preserved after Load.
	t.Setenv("AXON_APP_NAME", "process-env")
	cfg, err = config.Load("")
	if err != nil {
		t.Fatalf("Load with process env: %v", err)
	}
	if cfg.App.Name != "process-env" {
		t.Fatalf("app.name = %q, want process-env", cfg.App.Name)
	}
	if got, ok := os.LookupEnv("AXON_APP_NAME"); !ok || got != "process-env" {
		t.Fatalf("process env after Load = %q, %v; want process-env", got, ok)
	}
}

func TestAppKeyringConfigDefaultsAndOverride(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	defaults, err := config.Load("")
	if err != nil {
		t.Fatalf("Load defaults: %v", err)
	}
	if defaults.App.PreviousKey != "" || len(defaults.App.PreviousKeys) != 0 {
		t.Fatalf("previous key defaults = %q %v", defaults.App.PreviousKey, defaults.App.PreviousKeys)
	}
	key1 := "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	key2 := "base64:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
	key3 := "base64:AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="
	toml := "[app]\nkey = \"" + key1 + "\"\nprevious_key = \"" + key2 + "\"\nprevious_keys = [\"" + key3 + "\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatalf("Load keyring config: %v", err)
	}
	if cfg.App.Key != key1 || cfg.App.PreviousKey != key2 || len(cfg.App.PreviousKeys) != 1 || cfg.App.PreviousKeys[0] != key3 {
		t.Fatalf("keyring config = key=%q prev=%q prevs=%v", cfg.App.Key, cfg.App.PreviousKey, cfg.App.PreviousKeys)
	}
	t.Setenv("AXON_APP_PREVIOUS_KEY", key2)
	envCfg, err := config.Load(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatalf("Load env override: %v", err)
	}
	if envCfg.App.PreviousKey != key2 {
		t.Fatalf("env previous_key = %q, want %q", envCfg.App.PreviousKey, key2)
	}
	key4 := "base64:AwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDA="
	t.Setenv("AXON_APP_PREVIOUS_KEYS", key3+","+key4)
	envCfg2, err := config.Load(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatalf("Load env previous_keys override: %v", err)
	}
	if len(envCfg2.App.PreviousKeys) != 2 || envCfg2.App.PreviousKeys[0] != key3 || envCfg2.App.PreviousKeys[1] != key4 {
		t.Fatalf("env previous_keys = %v, want [%s %s]", envCfg2.App.PreviousKeys, key3, key4)
	}
}

func TestExpandEnv(t *testing.T) {
	t.Setenv("AXON_APP_KEY", "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[app]\nkey = \"${AXON_APP_KEY}\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load("config.toml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.App.Key != "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" {
		t.Fatalf("key = %q, want env value from ${AXON_APP_KEY} placeholder", cfg.App.Key)
	}
}

func TestExpandEnvPlaceholderDefaultsAndShortNames(t *testing.T) {
	t.Setenv("TEST_APP_NAME", "") // set-but-empty falls back to the default
	t.Setenv("TEST_APP_URL", "literal-${TEST_APP_NAME}")
	t.Setenv("TEST_DB_DRIVER", "mysql")
	t.Setenv("TEST_DB_HOST", "db.internal")
	t.Setenv("TEST_DB_PORT", "3307")
	t.Setenv("TEST_SERVER_PORT", "9999")
	t.Setenv("TEST_CORS_ORIGINS", "https://a.com,https://b.com")
	t.Setenv("TEST_LOG_DAILY", "false")
	if old, ok := os.LookupEnv("TEST_MISSING_PLACEHOLDER"); ok {
		t.Cleanup(func() { _ = os.Setenv("TEST_MISSING_PLACEHOLDER", old) })
	} else {
		t.Cleanup(func() { _ = os.Unsetenv("TEST_MISSING_PLACEHOLDER") })
	}
	_ = os.Unsetenv("TEST_MISSING_PLACEHOLDER")
	dir := t.TempDir()
	t.Chdir(dir)
	content := `
[app]
name = "${TEST_APP_NAME:-fallback-app}"
url = "${TEST_APP_URL}"
[database.connections.main]
driver = "${TEST_MISSING_PLACEHOLDER:-sqlite}"
host = "${TEST_DB_HOST:-127.0.0.1}"
port = "${TEST_DB_PORT:-3306}"
database = "${TEST_MISSING_PLACEHOLDER:-storage/app.db}"
[server]
port = "${TEST_SERVER_PORT:-8080}"
[cors]
allowed_origins = "${TEST_CORS_ORIGINS:-https://default.example}"
[log.file]
daily = "${TEST_LOG_DAILY:-true}"
`
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load("config.toml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.App.Name != "fallback-app" {
		t.Fatalf("app.name = %q, want fallback default", cfg.App.Name)
	}
	if cfg.App.URL != "literal-${TEST_APP_NAME}" {
		t.Fatalf("env literal value was expanded: %q", cfg.App.URL)
	}
	conn := cfg.Database.Connections["main"]
	if conn.Driver != "sqlite" || conn.Host != "db.internal" || conn.Port != 3307 || conn.Database != "storage/app.db" {
		t.Fatalf("database connection = %+v", conn)
	}
	if cfg.Server.Port != 9999 {
		t.Fatalf("server.port = %d, want 9999", cfg.Server.Port)
	}
	if len(cfg.Cors.AllowedOrigins) != 2 || cfg.Cors.AllowedOrigins[0] != "https://a.com" || cfg.Cors.AllowedOrigins[1] != "https://b.com" {
		t.Fatalf("cors.allowed_origins = %v", cfg.Cors.AllowedOrigins)
	}
	if cfg.Log.File.Daily {
		t.Fatal("log.file.daily = true, want false from placeholder env")
	}
}

func unsetEnvForTest(t *testing.T, key string) {
	t.Helper()
	old, ok := os.LookupEnv(key)
	t.Cleanup(func() {
		if ok {
			_ = os.Setenv(key, old)
		} else {
			_ = os.Unsetenv(key)
		}
	})
	_ = os.Unsetenv(key)
}

func TestExpandEnvPlaceholderEdgeCases(t *testing.T) {
	t.Setenv("EDGE_EMPTY", "")
	t.Setenv("EDGE_SET", "debug")
	unsetEnvForTest(t, "EDGE_UNSET")
	dir := t.TempDir()
	t.Chdir(dir)
	content := `
[app]
name = "${EDGE_UNSET}"
url = "${EDGE_UNSET:-}"
previous_key = "${EDGE_UNSET:-a:-b}"
[server]
host = "${EDGE_EMPTY:-fallback-host}"
[log]
level = "${EDGE_SET:-info}"
`
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load("config.toml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.App.Name != "" || cfg.App.URL != "" || cfg.App.PreviousKey != "a:-b" {
		t.Fatalf("app edge placeholders = name:%q url:%q previous_key:%q", cfg.App.Name, cfg.App.URL, cfg.App.PreviousKey)
	}
	if cfg.Server.Host != "fallback-host" {
		t.Fatalf("server.host = %q, want fallback for empty env", cfg.Server.Host)
	}
	if cfg.Log.Level != "debug" {
		t.Fatalf("log.level = %q, want debug", cfg.Log.Level)
	}
}

func TestEnv(t *testing.T) {
	t.Setenv("AXON_TEST_KEY", "hello")
	if got := config.Env("AXON_TEST_KEY", "def"); got != "hello" {
		t.Fatalf("Env = %q, want hello", got)
	}
	if got := config.Env("AXON_MISSING", "def"); got != "def" {
		t.Fatalf("Env default = %q, want def", got)
	}
}

func TestExpandEnvPreservesLiteralDollar(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	content := `
[app]
key = "p@ss$word"
[database.connections.main]
driver = "mysql"
password = "pa$$word"
`
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.App.Key != "p@ss$word" {
		t.Fatalf("app.key = %q, want literal $ preserved", cfg.App.Key)
	}
	if got := cfg.Database.Connections["main"].Password; got != "pa$$word" {
		t.Fatalf("password = %q, want literal $$ preserved", got)
	}
}

func TestCapabilityEnabledFlagsDefaultAndDisable(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	defaults, err := config.Load("")
	if err != nil {
		t.Fatalf("Load defaults: %v", err)
	}
	if !defaults.Redis.IsEnabled() || !defaults.JWT.IsEnabled() || !defaults.I18n.IsEnabled() ||
		!defaults.WS.IsEnabled() || !defaults.Queue.IsEnabled() {
		t.Fatal("capability flags should default enabled")
	}
	content := `[redis]
enabled = false
[jwt]
enabled = false
[i18n]
enabled = false
[ws]
enabled = false
[queue]
enabled = false
`
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load disabled flags: %v", err)
	}
	if cfg.Redis.IsEnabled() || cfg.JWT.IsEnabled() || cfg.I18n.IsEnabled() || cfg.WS.IsEnabled() || cfg.Queue.IsEnabled() {
		t.Fatalf("flags not disabled: redis=%v jwt=%v i18n=%v ws=%v queue=%v",
			cfg.Redis.IsEnabled(), cfg.JWT.IsEnabled(), cfg.I18n.IsEnabled(), cfg.WS.IsEnabled(), cfg.Queue.IsEnabled())
	}
}
