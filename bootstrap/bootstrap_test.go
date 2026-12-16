package bootstrap_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
)

func writeLocales(t *testing.T, dir string) string {
	t.Helper()
	locales := filepath.Join(dir, "locales")
	if err := os.MkdirAll(locales, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locales, "zh.toml"), []byte("hello = \"你好\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locales, "en.toml"), []byte("hello = \"Hello\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return locales
}

func testConfig(t *testing.T, redisAddr string) string {
	t.Helper()
	dir := t.TempDir()
	locales := writeLocales(t, dir)
	toml := fmt.Sprintf(`
[app]
name = "test"
env = "local"
key = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

[i18n]
default = "zh"
languages = ["zh", "en"]
dir = %q

[database]
default = "main"

[database.connections.main]
driver = "sqlite"
database = %q

[redis]
addr = %q

[cache]
driver = "memory"

[cron]
enabled = false

[jwt]
default = "default"

[jwt.guards.default]
secret = "0123456789abcdef0123456789abcdef"
`, locales, filepath.Join(dir, "app.db"), redisAddr)
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(toml), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestConfigure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())

	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:       "test",
		Version:    "0.0.0",
		ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.Storage.Disks["documents"] = config.StorageDisk{Driver: "local", Path: "/documents"}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()

	fs := app.Filesystem()
	if fs == nil {
		t.Fatal("Filesystem is nil")
	}
	if _, err := fs.Disk("documents"); err != nil {
		t.Fatalf("documents disk not configured by Configure: %v", err)
	}
}

func TestBootstrapHealthAndReady(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())

	app, err := bootstrap.Bootstrap(bootstrap.Options{Name: "test", Version: "0.0.0", ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	gin.SetMode(gin.TestMode) // silence debug route logs

	do := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		app.Router().Handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}

	if w := do("/healthz"); w.Code != http.StatusOK {
		t.Fatalf("healthz = %d", w.Code)
	}
	if w := do("/readyz"); w.Code != http.StatusOK {
		t.Fatalf("readyz = %d, body=%s", w.Code, w.Body.String())
	}

	// DB down → readyz 503
	if err := app.Database().Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	if w := do("/readyz"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz after db close = %d, want 503", w.Code)
	}

	bootstrap.RunCloseHooks()
}

func TestBootstrapMissingDB(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	dir := t.TempDir()
	toml := fmt.Sprintf(`
[app]
key = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

[redis]
addr = %q

[cache]
driver = "memory"

[jwt.guards.default]
secret = "0123456789abcdef0123456789abcdef"
`, mr.Addr())
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}

	// no database configured → the database provider Boot must fail (not the
	// app.key check, which a valid key now passes)
	_, err := bootstrap.Bootstrap(bootstrap.Options{Name: "test", Version: "0.0.0", ConfigPath: path})
	if err == nil {
		t.Fatal("expected error for missing database connection")
	}
	if !strings.Contains(err.Error(), "database") {
		t.Fatalf("expected database error, got: %v", err)
	}
}
