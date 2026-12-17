package minimal_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/minimal"
)

func writeMinimalConfig(t *testing.T, port int) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	cfg := `[app]
name = "minimal-api"
env = "local"
[server]
host = "127.0.0.1"
port = 0
read_timeout = 2
write_timeout = 2
shutdown_timeout = 2
[log]
level = "error"
format = "console"
output = "stdout"
`
	if port > 0 {
		cfg = strings.Replace(cfg, "port = 0", "port = "+strconv.Itoa(port), 1)
	}
	if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestMinimalAppRoutesAndShutdown(t *testing.T) {
	cfgPath := writeMinimalConfig(t, 0)
	app, err := minimal.New(minimal.Options{
		ConfigPath: cfgPath,
		Register: func(e *gin.Engine) error {
			e.GET("/api/ping", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
			return nil
		},
	})
	if err != nil {
		t.Fatalf("minimal.New: %v", err)
	}
	defer func() { _ = app.Close() }()
	if app.Name() != "minimal-api" || app.Config().App.Name != "minimal-api" {
		t.Fatalf("name = %q / %q", app.Name(), app.Config().App.Name)
	}
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()
	for _, path := range []string{"/healthz", "/readyz"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d", path, resp.StatusCode)
		}
	}
	resp, err := http.Get(srv.URL + "/api/ping")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("GET /api/ping = %d %s", resp.StatusCode, body)
	}
}

func TestMinimalAppServeGracefulShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	cfgPath := writeMinimalConfig(t, port)
	app, err := minimal.New(minimal.Options{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("minimal.New: %v", err)
	}
	defer func() { _ = app.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	base := "http://127.0.0.1:" + itoa(port)
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get(base + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("service did not become ready: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("minimal Run after shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("minimal Run did not stop after context cancellation")
	}
}

func TestMinimalDependenciesExcludeOptionalHeavyStacks(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", ".")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, out)
	}
	forbidden := []string{
		"github.com/redis/go-redis",
		"github.com/golang-jwt/jwt",
		"github.com/nicksnyder/go-i18n",
		"github.com/aliyun/",
		"github.com/tencentcloud/",
		"github.com/huaweicloud/",
		"github.com/minio/minio-go",
		"github.com/qiniu/go-sdk",
		"github.com/apache/rocketmq",
		"github.com/nsqio/go-nsq",
		"github.com/rabbitmq/amqp091-go",
	}
	deps := string(out)
	for _, bad := range forbidden {
		if strings.Contains(deps, bad) {
			t.Fatalf("minimal package dependency graph includes optional stack %q", bad)
		}
	}
}
