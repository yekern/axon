package bootstrap_test

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/brianvoe/gofakeit/v7"
	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/cookie"
	"github.com/yekern/axon/crypt"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/factory"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/sms"
	"github.com/yekern/axon/support"
	"github.com/yekern/axon/tracing"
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

func TestBootstrapCookie(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:       "test",
		Version:    "0.0.0",
		ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/cookie/set", func(c *router.Context) {
				mgr := c.Cookies()
				if mgr == nil {
					c.Fail(axonhttp.ErrInternal)
					return
				}
				if err := mgr.Set(c.Context, "pref", "zh", cookie.WithMaxAge(60)); err != nil {
					c.Fail(axonhttp.ErrInternal)
					return
				}
				c.Success(nil)
			})
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	if app.Cookie() == nil {
		t.Fatal("Application.Cookie() is nil")
	}
	rec := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cookie/set", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie set status = %d body=%s", rec.Code, rec.Body.String())
	}
	var set *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "pref" {
			set = ck
		}
	}
	if set == nil || set.Value != "zh" || !set.HttpOnly || set.SameSite != http.SameSiteLaxMode {
		t.Fatalf("Set-Cookie = %v", rec.Header().Values("Set-Cookie"))
	}
}

func TestBootstrapRejectsInvalidCookieConfig(t *testing.T) {
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:       "test",
		Version:    "0.0.0",
		ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.Cookie.SameSite = "bogus"
			return nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "cookie.same_site") {
		t.Fatalf("invalid cookie.same_site err = %v, want validation error", err)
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

type bootstrapTestNotification struct{}

func (bootstrapTestNotification) Channels() []string { return []string{"mail"} }

func (bootstrapTestNotification) Mail() *mail.Message {
	return &mail.Message{To: []string{"a@example.com"}, Subject: "S", Text: "T"}
}

func (bootstrapTestNotification) Sms() *sms.SendRequest { return nil }

func (bootstrapTestNotification) Ws() (string, any) { return "", nil }

func TestBootstrapNotifier(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	var sawWS, sawNotifier bool
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			sawWS = a.WebSocket() != nil
			sawNotifier = a.Notifier() != nil
			a.Router().GET("/notify", func(c *router.Context) {
				if err := a.Notifier().Send(c.Request.Context(), bootstrapTestNotification{}); err != nil {
					c.String(http.StatusInternalServerError, err.Error())
					return
				}
				c.String(http.StatusOK, "ok")
			})
			a.Router().GET("/notify-async", func(c *router.Context) {
				if err := a.Notifier().SendAsync(c.Request.Context(), bootstrapTestNotification{}); err != nil {
					c.String(http.StatusInternalServerError, err.Error())
					return
				}
				c.String(http.StatusOK, "ok")
			})
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	if !sawWS || !sawNotifier {
		t.Fatalf("provider saw ws=%v notifier=%v, want both non-nil", sawWS, sawNotifier)
	}
	if app.WebSocket() == nil || app.Notifier() == nil {
		t.Fatal("assembled WebSocket/Notifier must be non-nil")
	}
	for _, path := range []string{"/notify", "/notify-async"} {
		w := httptest.NewRecorder()
		app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK || w.Body.String() != "ok" {
			t.Fatalf("GET %s = %d %q", path, w.Code, w.Body.String())
		}
	}
}

type bootstrapTraceCollector struct {
	coltracepb.UnimplementedTraceServiceServer
	mu    sync.Mutex
	spans []bootstrapCollectedSpan
}

type bootstrapCollectedSpan struct {
	name    string
	service string
}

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
func prepareBootstrapGlobals(t *testing.T) {
	t.Helper()
	oldMode := gin.Mode()
	oldDBEnv := database.CurrentEnv()
	oldDBStrategy := database.IDStrategy()
	oldDBNode := database.SnowflakeNodeID()
	oldLogger := logger.Snapshot()
	t.Cleanup(func() {
		gin.SetMode(oldMode)
		database.SetEnv(oldDBEnv)
		database.SetIDStrategy(oldDBStrategy)
		_ = database.SetNodeID(oldDBNode)
		logger.Sync()
		logger.Restore(oldLogger)
	})
	if err := logger.Init(config.LogConfig{Level: "error", Format: "console", Output: "stdout"}); err != nil {
		t.Fatalf("logger.Init: %v", err)
	}
	gin.SetMode(gin.TestMode)
	database.SetEnv("previous-env")
	database.SetIDStrategy("auto")
	if err := database.SetNodeID(37); err != nil {
		t.Fatalf("SetNodeID: %v", err)
	}
}

type prodStubMailer struct{}

func (prodStubMailer) Send(context.Context, mail.Message) error { return nil }

type prodStubMailDriver struct{}

func (prodStubMailDriver) Name() string { return "prod-mail" }
func (prodStubMailDriver) Open(*config.MailConfig) (mail.Mailer, error) {
	return prodStubMailer{}, nil
}

type prodStubSMSSender struct{}

func (prodStubSMSSender) Send(context.Context, sms.SendRequest) (*sms.SendResult, error) {
	return &sms.SendResult{}, nil
}

type prodStubSMSDriver struct{}

func (prodStubSMSDriver) Name() string { return "prod-sms" }
func (prodStubSMSDriver) Open(*config.SmsConfig) (sms.Sender, error) {
	return prodStubSMSSender{}, nil
}

func productionMailDrivers() []mail.Driver { return []mail.Driver{prodStubMailDriver{}} }
func productionSmsDrivers() []sms.Driver   { return []sms.Driver{prodStubSMSDriver{}} }

func configureProductionBase(cfg *config.Config, logPath string) {
	cfg.App.Env = "production"
	cfg.Session.Secure = true
	cfg.Cookie.Secure = true
	cfg.Mail.Driver = "prod-mail"
	cfg.Sms.Driver = "prod-sms"
	cfg.APIDocs.Enabled = false
	cfg.Log.File.Path = logPath
}

func TestBootstrapProductionSecurityValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name   string
		mutate func(*config.Config)
		want   string
	}{
		{
			name:   "insecure_session",
			mutate: func(c *config.Config) { c.Session.Secure = false },
			want:   "session.secure must be true in production",
		},
		{
			name:   "insecure_cookie",
			mutate: func(c *config.Config) { c.Cookie.Secure = false },
			want:   "cookie.secure must be true in production",
		},
		{
			name:   "wildcard_proxy",
			mutate: func(c *config.Config) { c.Server.TrustedProxies = []string{"*"} },
			want:   "trusted_proxies",
		},
		{
			name:   "all_addresses_proxy",
			mutate: func(c *config.Config) { c.Server.TrustedProxies = []string{"0.0.0.0/0"} },
			want:   "trusts all addresses",
		},
		{
			name: "api_docs_enabled",
			mutate: func(c *config.Config) {
				c.APIDocs.Enabled = true
				c.APIDocs.ScalarJSURL = "https://cdn.example.com/scalar.js"
			},
			want: "api_docs.enabled must be false in production",
		},
		{
			name: "rocketmq_missing_endpoint",
			mutate: func(c *config.Config) {
				c.Queue.Driver = "rocketmq"
			},
			want: "no endpoint",
		},
		{
			name: "rocketmq_half_credentials",
			mutate: func(c *config.Config) {
				c.Queue.Driver = "rocketmq"
				c.Queue.RocketMQ = config.RocketMQConfig{Endpoint: "127.0.0.1:9876", AccessKey: "ak"}
			},
			want: "access_key and secret_key",
		},
		{
			name: "nsq_empty_nsqd",
			mutate: func(c *config.Config) {
				c.Queue.Driver = "nsq"
			},
			want: "no nsqd",
		},
		{
			name: "nsq_invalid_nsqd",
			mutate: func(c *config.Config) {
				c.Queue.Driver = "nsq"
				c.Queue.NSQ.NSQD = []string{"not-an-address"}
			},
			want: "invalid nsqd",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mr := miniredis.RunT(t)
			cfgPath := testConfig(t, mr.Addr())
			logPath := filepath.Join(t.TempDir(), "app.log")
			_, err := bootstrap.Bootstrap(bootstrap.Options{
				Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
				MailDrivers: productionMailDrivers(),
				SmsDrivers:  productionSmsDrivers(),
				Configure: func(cfg *config.Config) error {
					configureProductionBase(cfg, logPath)
					tc.mutate(cfg)
					return nil
				},
			})
			bootstrap.RunCloseHooks()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Bootstrap error = %v, want %q", err, tc.want)
			}
		})
	}
}

type staticQueueDriver struct {
	name string
	q    queue.Queue
}

func (d staticQueueDriver) Name() string { return d.name }
func (d staticQueueDriver) Open(config.QueueConfig, *goredis.Client) (queue.Queue, error) {
	return d.q, nil
}

type probeQueue struct {
	probeErr error
}

func (q *probeQueue) Publish(context.Context, string, *queue.Message, ...queue.PublishOption) error {
	return nil
}
func (q *probeQueue) Consume(context.Context, string, string, queue.Handler, ...queue.ConsumeOption) error {
	return nil
}
func (q *probeQueue) Close() error { return nil }
func (q *probeQueue) Probe(context.Context) error {
	return q.probeErr
}

func TestBootstrapQueueProbeReportsFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	pq := &probeQueue{probeErr: errors.New("queue probe failed")}
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "queue-probe", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
		QueueDrivers: []queue.Driver{staticQueueDriver{name: "redis", q: pq}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	w := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "queue probe failed") {
		t.Fatalf("/readyz = %d body=%s, want queue probe failure", w.Code, w.Body.String())
	}
}

func TestBootstrapProductionExperimentalQueueWarns(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, driver := range []string{"nsq", "rocketmq"} {
		t.Run(driver, func(t *testing.T) {
			mr := miniredis.RunT(t)
			cfgPath := testConfig(t, mr.Addr())
			logPath := filepath.Join(t.TempDir(), driver+".log")
			qcfg := config.QueueConfig{Driver: driver}
			switch driver {
			case "nsq":
				qcfg.NSQ.NSQD = []string{"127.0.0.1:4150"}
			case "rocketmq":
				qcfg.RocketMQ = config.RocketMQConfig{Endpoint: "127.0.0.1:9876", AccessKey: "ak", SecretKey: "sk"}
			}
			app, err := bootstrap.Bootstrap(bootstrap.Options{
				Name: "experimental-queue", Version: "0.0.0", ConfigPath: cfgPath,
				MailDrivers: productionMailDrivers(),
				SmsDrivers:  productionSmsDrivers(),
				QueueDrivers: []queue.Driver{
					staticQueueDriver{name: driver, q: &probeQueue{}},
				},
				Configure: func(cfg *config.Config) error {
					configureProductionBase(cfg, logPath)
					cfg.Queue = qcfg
					return nil
				},
			})
			if err != nil {
				t.Fatalf("Bootstrap %s: %v", driver, err)
			}
			_ = app
			bootstrap.RunCloseHooks()
			logger.Sync()
			raw, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatalf("read log: %v", err)
			}
			got := string(raw)
			if !strings.Contains(got, "experimental") || !strings.Contains(got, "not been verified against a real broker") {
				t.Fatalf("production %s log missing experimental warning: %q", driver, got)
			}
		})
	}
}

func TestBootstrapAcceptsValidProductionConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	logPath := filepath.Join(t.TempDir(), "app.log")
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		MailDrivers: productionMailDrivers(),
		SmsDrivers:  productionSmsDrivers(),
		Configure: func(cfg *config.Config) error {
			configureProductionBase(cfg, logPath)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap valid production config: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	if app == nil {
		t.Fatal("nil app")
	}
}

func TestBootstrapInvalidConfigLeavesRuntimeEnvUntouched(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldMode := gin.Mode()
	t.Cleanup(func() {
		gin.SetMode(oldMode)
	})
	cases := []struct {
		name   string
		mutate func(string) string
		want   string
	}{
		{
			name: "invalid_session",
			mutate: func(s string) string {
				return s + "\n[session]\nsame_site = \"none\"\nsecure = false\n"
			},
			want: "session.same_site",
		},
		{
			name: "invalid_timezone",
			mutate: func(s string) string {
				return strings.Replace(s, "name = \"test\"", "name = \"test\"\ntimezone = \"Not/A_Zone\"", 1)
			},
			want: "app.timezone",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mr := miniredis.RunT(t)
			cfgPath := testConfig(t, mr.Addr())
			raw, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfgPath, []byte(tc.mutate(string(raw))), 0o644); err != nil {
				t.Fatal(err)
			}
			beforeLocal := time.Local
			gin.SetMode(gin.TestMode)
			_, err = bootstrap.Bootstrap(bootstrap.Options{Name: "test", Version: "0.0.0", ConfigPath: cfgPath})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Bootstrap error = %v, want %q", err, tc.want)
			}
			if time.Local != beforeLocal {
				t.Fatalf("time.Local mutated on config failure: got %q", time.Local)
			}
			if gin.Mode() != gin.TestMode {
				t.Fatalf("gin.Mode mutated on config failure: got %q", gin.Mode())
			}
			if _, statErr := os.Stat(filepath.Join(filepath.Dir(cfgPath), "app.db")); !os.IsNotExist(statErr) {
				t.Fatalf("database file opened before validation failed: %v", statErr)
			}
		})
	}
}

func TestBootstrapConfigureFailureLeavesRuntimeEnvUntouched(t *testing.T) {
	prepareBootstrapGlobals(t)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	prevLogger := logger.L()
	beforeLocal := time.Local
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.App.Timezone = "Asia/Tokyo"
			return errors.New("configure failed")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "configure failed") {
		t.Fatalf("Bootstrap error = %v, want configure failure", err)
	}
	if time.Local != beforeLocal {
		t.Fatalf("time.Local mutated on Configure failure: got %q", time.Local)
	}
	if gin.Mode() != gin.TestMode {
		t.Fatalf("gin.Mode mutated on Configure failure: got %q", gin.Mode())
	}
	if logger.L() != prevLogger {
		t.Fatal("logger global mutated on Configure failure")
	}
	if database.CurrentEnv() != "previous-env" || database.IDStrategy() != "auto" || database.SnowflakeNodeID() != 37 {
		t.Fatalf("database globals mutated on Configure failure: env=%q strategy=%q node=%d",
			database.CurrentEnv(), database.IDStrategy(), database.SnowflakeNodeID())
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(cfgPath), "app.db")); !os.IsNotExist(err) {
		t.Fatalf("database file opened before Configure failed: %v", err)
	}
}

func TestBootstrapProviderFailureRestoresRuntimeGlobals(t *testing.T) {
	prepareBootstrapGlobals(t)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	prevLogger := logger.L()
	beforeLocal := time.Local
	called := false
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(*axon.Application) error {
			called = true
			return errors.New("provider failed")
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "provider failed") {
		t.Fatalf("Bootstrap error = %v, want provider failure", err)
	}
	if !called {
		t.Fatal("provider was not invoked")
	}
	if time.Local != beforeLocal {
		t.Fatalf("time.Local mutated after provider failure: got %q", time.Local)
	}
	if gin.Mode() != gin.TestMode {
		t.Fatalf("gin.Mode not restored after provider failure: got %q", gin.Mode())
	}
	if logger.L() != prevLogger {
		t.Fatal("logger global not restored after provider failure")
	}
	if database.CurrentEnv() != "previous-env" || database.IDStrategy() != "auto" || database.SnowflakeNodeID() != 37 {
		t.Fatalf("database globals not restored after provider failure: env=%q strategy=%q node=%d",
			database.CurrentEnv(), database.IDStrategy(), database.SnowflakeNodeID())
	}
}

func TestApplicationLifecycleHookAndProbeIsolation(t *testing.T) {
	app := axon.NewApplication("lifecycle", "0.0.0")
	var order []string
	app.OnClose(nil)
	app.RegisterProbe("", nil)
	app.RegisterProbe("nil-probe", nil)
	app.RegisterProbe("bad", func() error { return errors.New("bad probe") })
	app.RegisterProbe("panic", func() error { panic("probe exploded") })
	app.OnClose(func() { order = append(order, "first") })
	app.OnClose(func() { panic("hook exploded") })
	app.OnClose(func() { order = append(order, "last") })
	app.Close()
	if len(order) != 2 || order[0] != "last" || order[1] != "first" {
		t.Fatalf("close hook order = %v, want [last first]", order)
	}
	app.Close() // idempotent: hooks already consumed
	if len(order) != 2 {
		t.Fatalf("second Close executed hooks again: %v", order)
	}
	failures := app.RunProbes()
	if len(failures) != 2 {
		t.Fatalf("probe failures = %v, want bad + panic", failures)
	}
	if err := failures["bad"]; err == nil || err.Error() != "bad probe" {
		t.Fatalf("bad probe failure = %v", err)
	}
	if err := failures["panic"]; err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("panic probe failure = %v, want panic error", err)
	}
	if _, ok := failures["nil-probe"]; ok {
		t.Fatalf("nil probe was registered: %v", failures)
	}
}

func TestApplicationLifecycleMultiAppIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	appA, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-a", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
	})
	if err != nil {
		t.Fatalf("Bootstrap A: %v", err)
	}
	appB, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-b", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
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

	var closedA, closedB int
	var orderA []string
	appA.OnClose(func() { orderA = append(orderA, "a1") })
	appA.OnClose(func() { panic("a hook panic") })
	appA.OnClose(func() { orderA = append(orderA, "a2") })
	appA.OnClose(func() { closedA++ })
	appB.OnClose(func() { closedB++ })
	probeACalls, probeBCalls := 0, 0
	appA.RegisterProbe("only-a", func() error { probeACalls++; return nil })
	appB.RegisterProbe("only-b", func() error { probeBCalls++; return errors.New("b failed") })

	failuresA := appA.RunProbes()
	failuresB := appB.RunProbes()
	if probeACalls != 1 || probeBCalls != 1 {
		t.Fatalf("probe calls A=%d B=%d, want 1/1", probeACalls, probeBCalls)
	}
	if _, ok := failuresA["only-b"]; ok {
		t.Fatal("app A ran app B's probe")
	}
	if _, ok := failuresB["only-a"]; ok {
		t.Fatal("app B ran app A's probe")
	}
	if err := failuresB["only-b"]; err == nil {
		t.Fatal("app B missing its probe failure")
	}

	appA.Close()
	if closedA != 1 || closedB != 0 {
		t.Fatalf("after A.Close hooks: A=%d B=%d, want 1/0", closedA, closedB)
	}
	if len(orderA) != 2 || orderA[0] != "a2" || orderA[1] != "a1" {
		t.Fatalf("A hook order after panic recovery = %v, want [a2 a1]", orderA)
	}
	appB.Close()
	if closedB != 1 {
		t.Fatalf("after B.Close B hooks = %d, want 1", closedB)
	}
}

func TestBootstrapReadyzRecoversPanicProbe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "readyz-panic", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.RegisterProbe("panic", func() error { panic("probe exploded") })
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	t.Cleanup(func() {
		app.Close()
		bootstrap.RunCloseHooks()
	})
	w := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz status = %d, want 503 (body=%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "panic") {
		t.Fatalf("/readyz body missing panic detail: %s", w.Body.String())
	}
}

type scopedPolicyA struct{}
type scopedPolicyB struct{}
type scopeFactoryUser struct {
	ID   uint
	Name string
}
type scopeRecord struct {
	database.Model
	Name string
}

type scopeEncrypted struct {
	database.Model
	Secret crypt.Encrypted
}

func (scopeEncrypted) TableName() string { return "scope_encrypted" }

type scopeSeeder struct{ called *bool }

func (s scopeSeeder) Run(context.Context) error {
	*s.called = true
	return nil
}

type allowScopedPolicy struct{}

func (allowScopedPolicy) Authorize(*support.Identity, string, any) bool { return true }

func TestTwoApplicationsScopedStateIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgA := testConfig(t, mr.Addr())
	cfgB := testConfig(t, mr.Addr())
	appA, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-a", Version: "0.0.0", ConfigPath: cfgA,
		Configure: func(cfg *config.Config) error {
			cfg.App.Name = "app-a"
			cfg.App.Env = "local"
			cfg.App.Timezone = "UTC"
			cfg.App.SnowflakeNode = 11
			cfg.App.Key = "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap A: %v", err)
	}
	appB, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-b", Version: "0.0.0", ConfigPath: cfgB,
		Configure: func(cfg *config.Config) error {
			cfg.App.Name = "app-b"
			cfg.App.Env = "dev"
			cfg.App.Timezone = "Asia/Shanghai"
			cfg.App.SnowflakeNode = 22
			cfg.App.Key = "base64:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap B: %v", err)
	}
	t.Cleanup(func() {
		appA.Close()
		appB.Close()
		bootstrap.RunCloseHooks()
	})
	if appA.Env() != "local" || appB.Env() != "dev" {
		t.Fatalf("env isolation: A=%q B=%q", appA.Env(), appB.Env())
	}
	if appA.Location().String() != "UTC" || appB.Location().String() != "Asia/Shanghai" {
		t.Fatalf("location isolation: A=%s B=%s", appA.Location(), appB.Location())
	}
	if appA.Cron() == nil || appB.Cron() == nil ||
		appA.Cron().Location().String() != "UTC" || appB.Cron().Location().String() != "Asia/Shanghai" {
		t.Fatalf("cron location isolation: A=%v B=%v", appA.Cron().Location(), appB.Cron().Location())
	}
	if appA.SnowflakeNode() != 11 || appB.SnowflakeNode() != 22 {
		t.Fatalf("node isolation: A=%d B=%d", appA.SnowflakeNode(), appB.SnowflakeNode())
	}
	if appA.Logger() == nil || appB.Logger() == nil || appA.Logger() == appB.Logger() {
		t.Fatal("logger instances are not isolated")
	}
	if appA.Cipher() == appB.Cipher() || appA.CryptScope().Default() != appA.Cipher() || appB.CryptScope().Default() != appB.Cipher() {
		t.Fatal("cipher scope isolation failed")
	}
	ctA, err := appA.Cipher().Encrypt("a-secret")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := appA.CryptScope().Default().Decrypt(ctA); err != nil || got != "a-secret" {
		t.Fatalf("appA scoped decrypt = %q, %v", got, err)
	}
	if _, err := appB.Cipher().Decrypt(ctA); err == nil {
		t.Fatal("appB cipher decrypted appA ciphertext")
	}

	// Policy registries are per Application while still seeing the default
	// compatibility registry fallback.
	appA.RegisterPolicy("scopedPolicyA", allowScopedPolicy{})
	id := &support.Identity{UserID: "u1"}
	if !appA.PolicyRegistry().Can(id, nil, "read", scopedPolicyA{}) {
		t.Fatal("appA scoped policy not visible to appA")
	}
	if appB.PolicyRegistry().Can(id, nil, "read", scopedPolicyA{}) {
		t.Fatal("appA scoped policy leaked into appB")
	}
	appB.RegisterPolicy("scopedPolicyB", allowScopedPolicy{})
	if appA.PolicyRegistry().Can(id, nil, "read", scopedPolicyB{}) {
		t.Fatal("appB scoped policy leaked into appA")
	}

	// Factory registries are per Application.
	factory.DefineIn(appA.Factories(), "scope_user_a", func(f *gofakeit.Faker) scopeFactoryUser {
		return scopeFactoryUser{Name: f.Name()}
	})
	gotUser := factory.MakeIn[scopeFactoryUser](appA.Factories(), "scope_user_a")
	if gotUser.Name == "" {
		t.Fatal("appA factory produced empty name")
	}
	for _, name := range appB.Factories().Names() {
		if name == "scope_user_a" {
			t.Fatal("appA factory definition leaked into appB")
		}
	}

	// Seeder registries are per Application.
	seeded := false
	appA.Seeders().Register("scope_seed_a", scopeSeeder{called: &seeded})
	if err := appA.Seeders().Run(context.Background(), "scope_seed_a"); err != nil || !seeded {
		t.Fatalf("appA seeder run = %v, called=%v", err, seeded)
	}
	for _, name := range appB.Seeders().Names() {
		if name == "scope_seed_a" {
			t.Fatal("appA seeder leaked into appB")
		}
	}

	// Database Model ID/NowFunc scope is per Application even though the
	// compatibility globals currently point at appB.
	if err := appA.DB().AutoMigrate(&scopeRecord{}); err != nil {
		t.Fatal(err)
	}
	if err := appB.DB().AutoMigrate(&scopeRecord{}); err != nil {
		t.Fatal(err)
	}
	recA := scopeRecord{Name: "a"}
	if err := appA.DB().Create(&recA).Error; err != nil {
		t.Fatal(err)
	}
	recB := scopeRecord{Name: "b"}
	if err := appB.DB().Create(&recB).Error; err != nil {
		t.Fatal(err)
	}
	nodeA := (uint64(recA.ID) >> 12) & 0x3ff
	nodeB := (uint64(recB.ID) >> 12) & 0x3ff
	if nodeA != 11 || nodeB != 22 {
		t.Fatalf("database node scope leaked: A=%d B=%d", nodeA, nodeB)
	}
	if appA.DB().Config.NowFunc().Location().String() != "UTC" ||
		appB.DB().Config.NowFunc().Location().String() != "Asia/Shanghai" {
		t.Fatal("database timestamp location scope leaked")
	}

	// Encrypted GORM fields use each Application's cipher scope, independent
	// of whichever Application owns the global compatibility default.
	if err := database.AutoMigrate(appA.DB(), &scopeEncrypted{}); err != nil {
		t.Fatalf("migrate encrypted A: %v", err)
	}
	if err := database.AutoMigrate(appB.DB(), &scopeEncrypted{}); err != nil {
		t.Fatalf("migrate encrypted B: %v", err)
	}
	prevDefault := crypt.Default()
	defer crypt.SetDefault(prevDefault)
	crypt.SetDefault(appA.Cipher())
	encA := scopeEncrypted{Secret: crypt.NewEncrypted("secret-a")}
	if err := appA.DB().Create(&encA).Error; err != nil {
		t.Fatalf("create encrypted A: %v", err)
	}
	encB := scopeEncrypted{Secret: crypt.NewEncrypted("secret-b")}
	if err := appB.DB().Create(&encB).Error; err != nil {
		t.Fatalf("create encrypted B: %v", err)
	}
	var rawA, rawB string
	if err := appA.DB().Raw("SELECT secret FROM scope_encrypted WHERE id = ?", encA.ID).Scan(&rawA).Error; err != nil {
		t.Fatal(err)
	}
	if err := appB.DB().Raw("SELECT secret FROM scope_encrypted WHERE id = ?", encB.ID).Scan(&rawB).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rawA, "v3:"+appA.Cipher().KeyID()+":") ||
		!strings.HasPrefix(rawB, "v3:"+appB.Cipher().KeyID()+":") {
		t.Fatalf("encrypted cipher scope leaked: A=%q B=%q", rawA, rawB)
	}
	crypt.SetDefault(appA.Cipher())
	var readA, readB scopeEncrypted
	if err := appA.DB().First(&readA, encA.ID).Error; err != nil || readA.Secret.String() != "secret-a" {
		t.Fatalf("read encrypted A = %q, %v", readA.Secret.String(), err)
	}
	if err := appB.DB().First(&readB, encB.ID).Error; err != nil || readB.Secret.String() != "secret-b" {
		t.Fatalf("read encrypted B = %q, %v", readB.Secret.String(), err)
	}
	if err := appA.DB().Model(&readA).Update("secret", crypt.NewEncrypted("secret-a2")).Error; err != nil {
		t.Fatalf("update encrypted A: %v", err)
	}
	if err := appA.DB().Raw("SELECT secret FROM scope_encrypted WHERE id = ?", encA.ID).Scan(&rawA).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rawA, "v3:"+appA.Cipher().KeyID()+":") {
		t.Fatalf("updated encrypted A key = %q", rawA)
	}

	// Failed startup with conflicting scoped config must restore compatibility
	// globals and leave the running Application's scoped state intact.
	failPath := testConfig(t, mr.Addr())
	_, err = bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-fail", Version: "0.0.0", ConfigPath: failPath,
		Configure: func(cfg *config.Config) error {
			cfg.App.Name = "app-fail"
			cfg.App.Env = "local"
			cfg.App.Timezone = "UTC"
			cfg.App.SnowflakeNode = 99
			return nil
		},
		Providers: []axon.Provider{func(*axon.Application) error {
			return errors.New("provider fail after scope apply")
		}},
	})
	if err == nil {
		t.Fatal("expected failing Bootstrap")
	}
	if appA.SnowflakeNode() != 11 || appB.SnowflakeNode() != 22 || appA.Location().String() != "UTC" {
		t.Fatal("failed bootstrap mutated existing Application scoped state")
	}
	if database.SnowflakeNodeID() != 22 {
		t.Fatalf("failed bootstrap did not restore global compatibility node: %d", database.SnowflakeNodeID())
	}
}

func TestBootstrapDefaultCipherOwnership(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prev := crypt.Default()
	t.Cleanup(func() { crypt.SetDefault(prev) })
	prevCipher, err := crypt.NewCipher("base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if err != nil {
		t.Fatal(err)
	}
	crypt.SetDefault(prevCipher)
	assertDefaultRoundTrip := func(t *testing.T, want, plain string) {
		t.Helper()
		if crypt.Default() == nil {
			t.Fatalf("%s: default cipher is nil", want)
		}
		ct, err := crypt.NewEncrypted(plain).Value()
		if err != nil {
			t.Fatalf("%s: Value: %v", want, err)
		}
		var got crypt.Encrypted
		if err := got.Scan(ct); err != nil {
			t.Fatalf("%s: Scan: %v", want, err)
		}
		if got.String() != plain {
			t.Fatalf("%s: round trip = %q, want %q", want, got.String(), plain)
		}
	}

	// Failed startup after cipher assembly must restore the prior cipher.
	mr := miniredis.RunT(t)
	_, err = bootstrap.Bootstrap(bootstrap.Options{
		Name: "cipher-fail", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
		Providers: []axon.Provider{func(*axon.Application) error {
			return errors.New("provider failed after cipher")
		}},
	})
	if err == nil {
		t.Fatal("expected provider failure")
	}
	if crypt.Default() != prevCipher {
		t.Fatal("failed startup did not restore previous default cipher")
	}
	assertDefaultRoundTrip(t, "previous after failure", "keep-working")

	// Successful close restores the prior cipher only when this app still owns
	// the default; a later owner must not be clobbered.
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "cipher-close", Version: "0.0.0", ConfigPath: testConfig(t, miniredis.RunT(t).Addr()),
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if crypt.Default() == prevCipher {
		t.Fatal("successful Bootstrap did not install its cipher")
	}
	app.Close()
	if crypt.Default() != prevCipher {
		t.Fatal("successful close did not restore previous default cipher")
	}
	assertDefaultRoundTrip(t, "previous after close", "still-working")

	app2, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "cipher-owner", Version: "0.0.0", ConfigPath: testConfig(t, miniredis.RunT(t).Addr()),
	})
	if err != nil {
		t.Fatalf("Bootstrap app2: %v", err)
	}
	otherCipher, err := crypt.NewCipher("base64:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=")
	if err != nil {
		app2.Close()
		t.Fatal(err)
	}
	crypt.SetDefault(otherCipher)
	app2.Close()
	if crypt.Default() != otherCipher {
		t.Fatal("closing app2 clobbered a later cipher owner")
	}
	crypt.SetDefault(prevCipher)
}

func TestPackageShimsIgnoreClosedActiveApplication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "closed-active", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	app.RegisterProbe("closed-app-probe", func() error { return errors.New("closed app probe") })
	app.Close()
	failures := bootstrap.RunProbes()
	if _, ok := failures["closed-app-probe"]; ok {
		t.Fatal("package probe shim targeted a closed Application")
	}
	bootstrap.RegisterProbe("closed-active-fallback-probe", func() error {
		return errors.New("fallback probe")
	})
	failures = bootstrap.RunProbes()
	if err := failures["closed-active-fallback-probe"]; err == nil {
		t.Fatal("package probe shim did not fall back after active app closed")
	}
}

func TestFailedBootstrapRestoresActiveAppAndTracing(t *testing.T) {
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

	appendTracing := func(path, service string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fmt.Fprintf(f, "\n[tracing]\nenabled = true\nendpoint = %q\nsample_ratio = 1\nservice_name = %q\n", lis.Addr().String(), service)
		_ = f.Close()
	}

	mr := miniredis.RunT(t)
	cfgA := testConfig(t, mr.Addr())
	appendTracing(cfgA, "app-old")
	appA, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-old", Version: "0.0.0", ConfigPath: cfgA,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/trace-old", func(c *router.Context) { c.String(http.StatusOK, "ok") })
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap old: %v", err)
	}
	t.Cleanup(func() {
		appA.Close()
		bootstrap.RunCloseHooks()
	})
	oldProbeRan := false
	appA.RegisterProbe("old-active-probe", func() error {
		oldProbeRan = true
		return nil
	})
	if !tracing.Enabled() {
		t.Fatal("first bootstrap tracing not enabled")
	}

	cfgB := testConfig(t, mr.Addr())
	appendTracing(cfgB, "app-fail")
	if _, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-fail", Version: "0.0.0", ConfigPath: cfgB,
		Providers: []axon.Provider{func(*axon.Application) error {
			return errors.New("provider failed after tracing")
		}},
	}); err == nil || !strings.Contains(err.Error(), "provider failed after tracing") {
		t.Fatalf("failed Bootstrap error = %v", err)
	}
	if !tracing.Enabled() {
		t.Fatal("failed bootstrap disabled previous tracing provider")
	}
	bootstrap.RunProbes()
	if !oldProbeRan {
		t.Fatal("failed bootstrap did not restore previous active Application")
	}

	w := httptest.NewRecorder()
	appA.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/trace-old", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /trace-old = %d %q", w.Code, w.Body.String())
	}
	bootstrap.RunCloseHooks()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if sp, ok := col.find("GET /trace-old"); ok {
			if sp.service != "app-old" {
				t.Fatalf("span service = %q, want app-old", sp.service)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("restored tracing provider did not export span")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestConcurrentBootstrapSerialized(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	started := make(chan struct{})
	release := make(chan struct{})
	appACh := make(chan *axon.Application, 1)
	errACh := make(chan error, 1)
	go func() {
		app, err := bootstrap.Bootstrap(bootstrap.Options{
			Name: "serial-a", Version: "0.0.0", ConfigPath: cfgPath,
			Providers: []axon.Provider{func(*axon.Application) error {
				close(started)
				<-release
				return nil
			}},
		})
		appACh <- app
		errACh <- err
	}()
	<-started

	appBCh := make(chan *axon.Application, 1)
	errBCh := make(chan error, 1)
	go func() {
		app, err := bootstrap.Bootstrap(bootstrap.Options{
			Name: "serial-b", Version: "0.0.0", ConfigPath: cfgPath,
		})
		appBCh <- app
		errBCh <- err
	}()
	select {
	case <-errBCh:
		t.Fatal("second Bootstrap overlapped the first (boot serialization missing)")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	appA := <-appACh
	errA := <-errACh
	appB := <-appBCh
	errB := <-errBCh
	if errA != nil || errB != nil {
		t.Fatalf("Bootstrap errors: A=%v B=%v", errA, errB)
	}
	t.Cleanup(func() {
		appA.Close()
		appB.Close()
		bootstrap.RunCloseHooks()
	})
	bProbeRan := false
	appB.RegisterProbe("serial-b-probe", func() error {
		bProbeRan = true
		return nil
	})
	bootstrap.RunProbes()
	if !bProbeRan {
		t.Fatal("active Application should be the last serialized bootstrap")
	}
}
