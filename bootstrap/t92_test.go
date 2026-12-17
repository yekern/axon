package bootstrap_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/router"
)

func startT92Collector(t *testing.T) (*bootstrapTraceCollector, string) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	col := &bootstrapTraceCollector{}
	coltracepb.RegisterTraceServiceServer(srv, col)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return col, lis.Addr().String()
}

func waitT92Span(t *testing.T, col *bootstrapTraceCollector, name, service string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		sp, ok := col.find(name)
		if ok && sp.service == service {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("collector missing span %q for service %q", name, service)
}

func waitT92FileContains(t *testing.T, path, want string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		b, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(b), want) {
			return string(b)
		}
		if time.Now().After(deadline) {
			t.Fatalf("log file %s missing %q (err=%v content=%q)", path, want, err, b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestConcurrentApplicationsLoggerAndTracingIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	colA, traceA := startT92Collector(t)
	colB, traceB := startT92Collector(t)

	logA := filepath.Join(t.TempDir(), "app-a.log")
	logB := filepath.Join(t.TempDir(), "app-b.log")
	cfgPathA := testConfig(t, mr.Addr())
	cfgPathB := testConfig(t, mr.Addr())

	appA, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-a", Version: "0.0.0", ConfigPath: cfgPathA,
		Configure: func(cfg *config.Config) error {
			cfg.App.Name = "app-a"
			cfg.Log.Output, cfg.Log.Format, cfg.Log.Level = "file", "json", "info"
			cfg.Log.File.Path = logA
			cfg.Tracing = config.TracingConfig{Enabled: true, Endpoint: traceA, ServiceName: "app-a", SampleRatio: 1}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/a", func(c *router.Context) { c.String(http.StatusOK, "a") })
			a.Router().GET("/a-after", func(c *router.Context) { c.String(http.StatusOK, "a2") })
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap A: %v", err)
	}
	appB, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-b", Version: "0.0.0", ConfigPath: cfgPathB,
		Configure: func(cfg *config.Config) error {
			cfg.App.Name = "app-b"
			cfg.Log.Output, cfg.Log.Format, cfg.Log.Level = "file", "json", "info"
			cfg.Log.File.Path = logB
			cfg.Tracing = config.TracingConfig{Enabled: true, Endpoint: traceB, ServiceName: "app-b", SampleRatio: 1}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/b", func(c *router.Context) { c.String(http.StatusOK, "b") })
			return nil
		}},
	})
	if err != nil {
		appA.Close()
		t.Fatalf("Bootstrap B: %v", err)
	}
	t.Cleanup(func() {
		appA.Close()
		appB.Close()
		bootstrap.RunCloseHooks()
	})
	if appA.Logger() == nil || appB.Logger() == nil || appA.Logger() == appB.Logger() {
		t.Fatal("Applications did not get independent logger instances")
	}

	do := func(app *axon.Application, path string) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		app.Router().Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, w.Code, w.Body.String())
		}
	}
	do(appA, "/a")
	do(appB, "/b")

	// Closing B must not stop A's logger or tracer provider.
	appB.Close()
	do(appA, "/a-after")
	appA.Close()

	contentA := waitT92FileContains(t, logA, `"path":"/a-after"`)
	contentB := waitT92FileContains(t, logB, `"path":"/b"`)
	if !strings.Contains(contentA, `"path":"/a"`) {
		t.Fatalf("log A missing first request: %q", contentA)
	}
	if strings.Contains(contentA, `"path":"/b"`) {
		t.Fatalf("log A received B request: %q", contentA)
	}
	if strings.Contains(contentB, `"path":"/a"`) || strings.Contains(contentB, `"path":"/a-after"`) {
		t.Fatalf("log B received A request: %q", contentB)
	}
	waitT92Span(t, colA, "GET /a", "app-a")
	waitT92Span(t, colA, "GET /a-after", "app-a")
	waitT92Span(t, colB, "GET /b", "app-b")
	if sp, ok := colB.find("GET /a-after"); ok {
		t.Fatalf("collector B received A's post-close span: %+v", sp)
	}
}
