package bootstrap

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/cli"
	"github.com/yekern/axon/bootstrap/internal/routerwire"
	"github.com/yekern/axon/bootstrap/internal/runtime"
)

func TestCloseApplicationRunsHooksOnce(t *testing.T) {
	app := axon.NewApplication("serve-test", "0.0.0")
	count := 0
	app.OnClose(func() { count++ })
	runtime.CloseApplication(app)
	runtime.CloseApplication(app)
	if count != 1 {
		t.Fatalf("closeApplication hook runs = %d, want 1", count)
	}
}

func TestServeStarts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	dir := t.TempDir()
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
	toml := fmt.Sprintf(`
[app]
env = "local"
key = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

[i18n]
default = "zh"
languages = ["zh", "en"]
dir = %q

[database.connections.main]
driver = "sqlite"
database = %q

[redis]
addr = %q

[cache]
driver = "memory"

[jwt.guards.default]
secret = "0123456789abcdef0123456789abcdef"

[server]
port = %d
`, locales, filepath.Join(dir, "app.db"), mr.Addr(), freePort(t))
	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	app, err := Bootstrap(Options{Name: "test", Version: "0.0.0", ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	gin.SetMode(gin.TestMode)

	go func() { _ = cli.Serve(app) }()

	addr := "http://" + net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", app.Config().Server.Port))
	var resp *http.Response
	for i := 0; i < 50; i++ {
		resp, err = http.Get(addr + "/healthz")
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("server did not start: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", resp.StatusCode)
	}
}

func TestStaticHandler(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "robots.txt"), []byte("robots"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "index.html"), []byte("index"), 0o644); err != nil {
		t.Fatal(err)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("next"))
	})
	h := routerwire.StaticHandler(next, dir)
	do := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	if w := do(http.MethodGet, "/robots.txt"); w.Code != 200 || w.Body.String() != "robots" {
		t.Fatalf("GET /robots.txt = %d %q", w.Code, w.Body.String())
	}
	if w := do(http.MethodPost, "/robots.txt"); w.Code != 200 || w.Body.String() != "next" {
		t.Fatalf("POST /robots.txt = %d %q, want next handler", w.Code, w.Body.String())
	}
	if w := do(http.MethodGet, "/sub/"); w.Code != 200 || w.Body.String() != "index" {
		t.Fatalf("GET /sub/ = %d %q", w.Code, w.Body.String())
	}
	if w := do(http.MethodGet, "/sub"); w.Code != 200 || w.Body.String() != "index" {
		t.Fatalf("GET /sub = %d %q, want index", w.Code, w.Body.String())
	}
	if w := do(http.MethodGet, "/missing"); w.Code != 200 || w.Body.String() != "next" {
		t.Fatalf("GET /missing = %d %q, want next", w.Code, w.Body.String())
	}
}

func TestStaticHandlerRejectsSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "real.txt"), []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "real.txt"), filepath.Join(dir, "alias.txt")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("next"))
	})
	h := routerwire.StaticHandler(next, dir)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/link/secret.txt", nil))
	if w.Body.String() != "next" {
		t.Fatalf("symlink escape served %q, want next handler", w.Body.String())
	}
	// In-root symlinks still resolve normally.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/alias.txt", nil))
	if w.Body.String() != "real" {
		t.Fatalf("in-root symlink served %q, want real", w.Body.String())
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
