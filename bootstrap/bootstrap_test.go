package bootstrap_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/bootstrap"
)

func testConfig(t *testing.T, redisAddr string) string {
	t.Helper()
	dir := t.TempDir()
	toml := fmt.Sprintf(`
[app]
name = "test"
env = "local"

[database]
default = "main"

[database.connections.main]
driver = "sqlite"
database = %q

[redis]
addr = %q

[cache]
driver = "memory"

[jwt]
default = "default"

[jwt.guards.default]
secret = "0123456789abcdef0123456789abcdef"
`, filepath.Join(dir, "app.db"), redisAddr)
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(toml), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestBootstrapHealthAndReady(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())

	app, err := bootstrap.Bootstrap("test", "0.0.0", cfgPath, nil, nil)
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

	// no database configured → the database provider Boot must fail
	if _, err := bootstrap.Bootstrap("test", "0.0.0", path, nil, nil); err == nil {
		t.Fatal("expected error for missing database connection")
	}
}
