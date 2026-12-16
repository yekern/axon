package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/bootstrap"
)

func TestGenerateKeys(t *testing.T) {
	appKey, err := generateAppKey()
	if err != nil {
		t.Fatalf("generateAppKey: %v", err)
	}
	if !strings.HasPrefix(appKey, "base64:") {
		t.Fatalf("app.key missing base64 prefix: %q", appKey)
	}
	secret, err := generateSecret()
	if err != nil {
		t.Fatalf("generateSecret: %v", err)
	}
	if len(secret) < 32 {
		t.Fatalf("jwt.secret too short: %d", len(secret))
	}
}

func TestServeStarts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	dir := t.TempDir()
	toml := fmt.Sprintf(`
[app]
env = "local"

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
`, filepath.Join(dir, "app.db"), mr.Addr(), freePort(t))
	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	app, err := bootstrap.Bootstrap("test", "0.0.0", cfgPath, nil, nil)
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

func TestRootCmdHasSubcommands(t *testing.T) {
	root := newRootCmd()
	names := map[string]bool{}
	for _, c := range root.Commands() {
		names[c.Name()] = true
	}
	for _, want := range []string{"serve", "migrate", "routes:list", "key:generate"} {
		if !names[want] {
			t.Fatalf("missing subcommand %q", want)
		}
	}
}
