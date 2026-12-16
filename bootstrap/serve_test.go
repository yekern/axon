package bootstrap

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
)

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

	go func() { _ = serve(app) }()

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

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
