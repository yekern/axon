package bootstrap_test

import (
	"context"
	"encoding/hex"
	"fmt"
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
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/router"
)

func (c *bootstrapTraceCollector) Export(_ context.Context, req *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, rs := range req.GetResourceSpans() {
		service := ""
		if res := rs.GetResource(); res != nil {
			for _, kv := range res.GetAttributes() {
				if kv.GetKey() == "service.name" {
					service = kv.GetValue().GetStringValue()
				}
			}
		}
		for _, ss := range rs.GetScopeSpans() {
			for _, sp := range ss.GetSpans() {
				c.spans = append(c.spans, bootstrapCollectedSpan{name: sp.GetName(), service: service})
			}
		}
	}
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

func (c *bootstrapTraceCollector) find(name string) (bootstrapCollectedSpan, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, sp := range c.spans {
		if sp.name == name {
			return sp, true
		}
	}
	return bootstrapCollectedSpan{}, false
}

func TestBootstrapTracing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	col := &bootstrapTraceCollector{}
	coltracepb.RegisterTraceServiceServer(srv, col)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	f, err := os.OpenFile(cfgPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open config: %v", err)
	}
	_, _ = fmt.Fprintf(f, "\n[tracing]\nenabled = true\nendpoint = %q\nsample_ratio = 1\n", lis.Addr().String())
	_ = f.Close()

	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/trace", func(c *router.Context) { c.String(http.StatusOK, "ok") })
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()

	w := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/trace", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /trace = %d %q", w.Code, w.Body.String())
	}
	// Flush the tracing provider via the LIFO close hooks; the collector stays
	// up until the span is observed.
	bootstrap.RunCloseHooks()

	deadline := time.Now().Add(3 * time.Second)
	for {
		if sp, ok := col.find("GET /trace"); ok {
			if sp.service != "test" {
				t.Fatalf("span service.name = %q, want app.name %q", sp.service, "test")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("trace span was not exported to the OTLP collector")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestBootstrapView(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("configured", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "layout.html"), []byte(`{{define "base"}}<p>{{template "content" .}}</p>{{end}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte(`{{define "content"}}{{t "hello"}}|{{csrf}}{{end}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		mr := miniredis.RunT(t)
		cfgPath := testConfig(t, mr.Addr())
		app, err := bootstrap.Bootstrap(bootstrap.Options{
			Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
			Configure: func(cfg *config.Config) error {
				cfg.View.Dir = dir
				return nil
			},
			Providers: []axon.Provider{func(a *axon.Application) error {
				a.Router().GET("/view", func(c *router.Context) { c.Render("page", nil) })
				return nil
			}},
		})
		if err != nil {
			t.Fatalf("Bootstrap: %v", err)
		}
		defer bootstrap.RunCloseHooks()
		if app.View() == nil {
			t.Fatal("app.View() is nil")
		}
		w := httptest.NewRecorder()
		app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/view", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET /view = %d %s", w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("Content-Type = %q", ct)
		}
		prefix, suffix := "<p>你好|", "</p>"
		body := w.Body.String()
		if !strings.HasPrefix(body, prefix) || !strings.HasSuffix(body, suffix) {
			t.Fatalf("GET /view body = %q", body)
		}
		tok := strings.TrimSuffix(strings.TrimPrefix(body, prefix), suffix)
		if len(tok) != 64 {
			t.Fatalf("rendered csrf token len = %d (%q), want 64", len(tok), tok)
		}
		if _, err := hex.DecodeString(tok); err != nil {
			t.Fatalf("rendered csrf token is not hex: %q", tok)
		}
		bootstrap.RunCloseHooks()
	})

	t.Run("missing dir", func(t *testing.T) {
		mr := miniredis.RunT(t)
		cfgPath := testConfig(t, mr.Addr())
		app, err := bootstrap.Bootstrap(bootstrap.Options{
			Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
			Configure: func(cfg *config.Config) error {
				cfg.View.Dir = filepath.Join(t.TempDir(), "does-not-exist")
				return nil
			},
		})
		if err != nil {
			t.Fatalf("Bootstrap: %v", err)
		}
		defer bootstrap.RunCloseHooks()
		if app.View() != nil {
			t.Fatal("missing view dir should leave app.View() nil")
		}
		bootstrap.RunCloseHooks()
	})

	t.Run("empty dir fails", func(t *testing.T) {
		mr := miniredis.RunT(t)
		cfgPath := testConfig(t, mr.Addr())
		empty := t.TempDir()
		_, err := bootstrap.Bootstrap(bootstrap.Options{
			Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
			Configure: func(cfg *config.Config) error {
				cfg.View.Dir = empty
				return nil
			},
		})
		if err == nil || !strings.Contains(err.Error(), "view") {
			t.Fatalf("empty view dir error = %v", err)
		}
	})

	t.Run("malformed template fails", func(t *testing.T) {
		mr := miniredis.RunT(t)
		cfgPath := testConfig(t, mr.Addr())
		bad := t.TempDir()
		if err := os.WriteFile(filepath.Join(bad, "bad.html"), []byte("{{if}}"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := bootstrap.Bootstrap(bootstrap.Options{
			Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
			Configure: func(cfg *config.Config) error {
				cfg.View.Dir = bad
				return nil
			},
		})
		if err == nil || !strings.Contains(err.Error(), "view") {
			t.Fatalf("malformed view error = %v", err)
		}
	})
}

func TestBootstrapViteAsset(t *testing.T) {
	gin.SetMode(gin.TestMode)
	viewsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(viewsDir, "page.html"), []byte(`{{define "content"}}{{asset "resources/js/app.js"}}{{end}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	publicDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(publicDir, "build", ".vite"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(publicDir, "build", ".vite", "manifest.json"),
		[]byte(`{"resources/js/app.js":{"file":"assets/app-123.js","isEntry":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.View.Dir = viewsDir
			cfg.Vite = config.ViteConfig{Enabled: true, PublicDir: publicDir, BuildDir: "build", HotFile: "hot"}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/v", func(c *router.Context) { c.Render("page", nil) })
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()

	do := func() string {
		w := httptest.NewRecorder()
		app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET /v = %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if got := do(); got != `<script type="module" src="/build/assets/app-123.js"></script>` {
		t.Fatalf("prod asset = %q", got)
	}
	if err := os.WriteFile(filepath.Join(publicDir, "hot"), []byte("http://localhost:5173"), 0o644); err != nil {
		t.Fatal(err)
	}
	hot := do()
	if !strings.Contains(hot, `src="http://localhost:5173/@vite/client"`) ||
		!strings.Contains(hot, `src="http://localhost:5173/resources/js/app.js"`) {
		t.Fatalf("hot asset = %q", hot)
	}
	bootstrap.RunCloseHooks()
}

func TestBootstrapHTTPClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ext := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"from":"external"}`))
	}))
	defer ext.Close()

	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.HttpClient.Timeout = 2
			cfg.HttpClient.Retry = 0
			cfg.HttpClient.AllowPrivateIPs = true // httptest server listens on loopback
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			if a.HTTPClient() == nil {
				return fmt.Errorf("HTTPClient is nil")
			}
			a.Router().GET("/ext", func(c *router.Context) {
				var out map[string]string
				if err := a.HTTPClient().Get(c.Request.Context(), ext.URL, &out); err != nil {
					c.Fail(axonhttp.ErrInternal)
					return
				}
				c.Success(out)
			})
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	w := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ext", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /ext = %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"from":"external"`) || !strings.Contains(w.Body.String(), `"code":0`) {
		t.Fatalf("GET /ext body = %s", w.Body.String())
	}
	bootstrap.RunCloseHooks()
}

func TestBootstrapDatabaseQueue(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.Queue.Driver = "database"
			cfg.Queue.Database.PollInterval = 10 * time.Millisecond
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	q := app.Queue()
	if q == nil {
		t.Fatal("Queue is nil")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 1)
	go func() {
		_ = q.Consume(ctx, "bootstrap.events", "g", func(_ context.Context, m *queue.Message) error {
			got <- string(m.Body)
			return nil
		})
	}()
	if err := q.Publish(ctx, "bootstrap.events", &queue.Message{ID: "1", Body: []byte("hello")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	select {
	case body := <-got:
		if body != "hello" {
			t.Fatalf("body = %q", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("database queue message not delivered")
	}
	cancel()
	bootstrap.RunCloseHooks()
}

func TestBootstrapDatabaseCache(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.Cache.Driver = "database"
			cfg.Cache.Database.Table = "bootstrap_cache"
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	c := app.Cache()
	if c == nil {
		t.Fatal("Cache is nil")
	}
	ctx := context.Background()
	if err := c.Set(ctx, "k", "v", 0); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if v, ok := c.Get(ctx, "k"); !ok || v != "v" {
		t.Fatalf("Get = %v, %v", v, ok)
	}
	ls, ok := c.(cache.AtomicLockStore)
	if !ok {
		t.Fatal("database cache must implement AtomicLockStore")
	}
	tok := "owner"
	if acquired, err := ls.SetNX(ctx, "lock", tok, time.Minute); err != nil || !acquired {
		t.Fatalf("SetNX = %v, %v", acquired, err)
	}
	if deleted, err := ls.CompareAndDelete(ctx, "lock", tok); err != nil || !deleted {
		t.Fatalf("CompareAndDelete = %v, %v", deleted, err)
	}
	bootstrap.RunCloseHooks()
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

// prepareBootstrapGlobals sets distinctive process-global values and restores
// the caller's state after the test. A concrete logger is initialized so
// pointer identity can verify failed boot rollback.
