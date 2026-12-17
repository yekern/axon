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

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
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

type bootstrapTestAuthorizer struct{ allowUser string }

func (a bootstrapTestAuthorizer) Check(id *support.Identity, required []string) bool {
	return id != nil && id.UserID == a.allowUser && len(required) == 1 && required[0] == "article:update"
}

// TestBootstrapContextCan verifies the assembled app injects app.Authorizer()
// (including Options.Authorizer overrides) under support.AuthorizerKey so
// Context.Can works end-to-end without a Policy.
func TestBootstrapContextCan(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:       "test",
		Version:    "0.0.0",
		ConfigPath: cfgPath,
		Authorizer: bootstrapTestAuthorizer{allowUser: "u1"},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/can", func(c *router.Context) {
				c.Set(string(support.IdentityKey), &support.Identity{UserID: c.Query("u")})
				c.String(http.StatusOK, fmt.Sprint(c.Can("article:update", struct{}{})))
			})
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()

	for _, tc := range []struct{ path, want string }{
		{"/can?u=u1", "true"},
		{"/can?u=u2", "false"},
		{"/can", "false"},
	} {
		w := httptest.NewRecorder()
		app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != http.StatusOK || w.Body.String() != tc.want {
			t.Fatalf("GET %s = %d %q, want 200 %q", tc.path, w.Code, w.Body.String(), tc.want)
		}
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
