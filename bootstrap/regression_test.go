package bootstrap_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	gorilla "github.com/gorilla/websocket"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/yekern/axon"
	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/crypt"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/websocket"
)

type recordingMailer struct{ calls int }

func (m *recordingMailer) Send(context.Context, mail.Message) error {
	m.calls++
	return nil
}

func TestBootstrapOptionsInjectCoreDependenciesAndRejectProviderSetters(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	customDB, err := database.NewManager(config.DatabaseConfig{
		Default: "main",
		Connections: map[string]config.DatabaseConnection{
			"main": {Driver: "sqlite", Database: filepath.Join(t.TempDir(), "override.db")},
		},
	}, 0)
	if err != nil {
		t.Fatalf("custom database: %v", err)
	}
	customRedis := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	customCipher, err := crypt.NewCipher("base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if err != nil {
		t.Fatalf("custom cipher: %v", err)
	}
	customLogger := zap.NewNop()
	customCache, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("custom cache: %v", err)
	}
	customJWT, err := auth.NewGuardRegistry(config.JWTConfig{
		Default: "default",
		Guards: map[string]config.JWTGuardConfig{
			"default": {Secret: "0123456789abcdef0123456789abcdef", Algo: "HS256", Issuer: "axon", Audience: "app", TTL: "2h", RefreshTTL: "720h"},
		},
	}, customCache)
	if err != nil {
		t.Fatalf("custom jwt: %v", err)
	}
	var providerErrs []string
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Database: customDB,
		Redis:    customRedis,
		Cipher:   customCipher,
		Logger:   customLogger,
		Cache:    customCache,
		JWT:      customJWT,
		Providers: []axon.Provider{func(a *axon.Application) error {
			checks := []struct {
				name string
				err  error
			}{
				{"database", a.SetDatabase(nil)},
				{"redis", a.SetRedis(nil)},
				{"cipher", a.SetCipher(nil)},
				{"logger", a.SetLogger(zap.NewNop())},
				{"cache", a.SetCache(nil)},
				{"jwt", a.SetJWT(nil)},
				{"authorizer", a.SetAuthorizer(nil)},
				{"env", a.SetEnv("production")},
				{"config", a.SetConfig(nil)},
				{"router", a.SetRouter(nil)},
				{"location", a.SetLocation(time.UTC)},
				{"id_strategy", a.SetIDStrategy("auto")},
				{"snowflake_node", a.SetSnowflakeNode(2)},
			}
			for _, c := range checks {
				if c.err == nil || !strings.Contains(c.err.Error(), c.name) ||
					!strings.Contains(c.err.Error(), "core dependency") ||
					!strings.Contains(c.err.Error(), "bootstrap.Options") {
					providerErrs = append(providerErrs, fmt.Sprintf("%s setter err = %v", c.name, c.err))
				}
			}
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	t.Cleanup(func() {
		_ = customDB.Close()
		_ = customRedis.Close()
	})
	if len(providerErrs) != 0 {
		t.Fatalf("provider-phase core setter errors: %v", providerErrs)
	}
	if app.Database() != customDB || app.Redis() != customRedis || app.Cipher() != customCipher ||
		app.Logger() != customLogger || app.Cache() != customCache || app.JWT() != customJWT {
		t.Fatal("Options construction-time injections were not applied")
	}
	origDB, origRedis := app.Database(), app.Redis()
	origCipher, origLogger, origCache := app.Cipher(), app.Logger(), app.Cache()
	origJWT := app.JWT()

	cases := []struct {
		name string
		set  func() error
	}{
		{"database", func() error { return app.SetDatabase(nil) }},
		{"redis", func() error { return app.SetRedis(nil) }},
		{"cipher", func() error { return app.SetCipher(nil) }},
		{"logger", func() error { return app.SetLogger(zap.NewNop()) }},
		{"cache", func() error { return app.SetCache(nil) }},
		{"jwt", func() error { return app.SetJWT(nil) }},
		{"authorizer", func() error { return app.SetAuthorizer(nil) }},
		{"mailer", func() error { return app.SetMailer(&recordingMailer{}) }},
	}
	for _, tc := range cases {
		err := tc.set()
		if err == nil || !strings.Contains(err.Error(), tc.name) || !strings.Contains(err.Error(), "sealed") {
			t.Fatalf("%s setter error = %v, want explicit sealed error naming the dependency", tc.name, err)
		}
	}
	if app.Database() != origDB || app.Redis() != origRedis || app.Cipher() != origCipher ||
		app.Logger() != origLogger || app.Cache() != origCache || app.JWT() != origJWT {
		t.Fatal("rejected runtime setter mutated a core dependency")
	}
}

func TestConcurrentDependencySettersRejectedAfterSeal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{Name: "test", Version: "0.0.0", ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	origDB, origRedis, origCipher := app.Database(), app.Redis(), app.Cipher()
	origLogger, origCache := app.Logger(), app.Cache()

	var wg sync.WaitGroup
	errCh := make(chan error, 256)
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			checks := []struct {
				name string
				set  func() error
			}{
				{"database", func() error { return app.SetDatabase(nil) }},
				{"redis", func() error { return app.SetRedis(nil) }},
				{"cipher", func() error { return app.SetCipher(nil) }},
				{"logger", func() error { return app.SetLogger(zap.NewNop()) }},
				{"cache", func() error { return app.SetCache(nil) }},
			}
			for _, c := range checks {
				if err := c.set(); err == nil || !strings.Contains(err.Error(), c.name) {
					errCh <- fmt.Errorf("%s setter err = %v", c.name, err)
				}
				_ = app.Database()
				_ = app.Redis()
				_ = app.Cipher()
				_ = app.Logger()
				_ = app.Cache()
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
	if app.Database() != origDB || app.Redis() != origRedis || app.Cipher() != origCipher ||
		app.Logger() != origLogger || app.Cache() != origCache {
		t.Fatal("concurrent rejected setters mutated application dependencies")
	}
}

func TestBootstrapWebSocketBusIsolatedPerApplication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	start := func(name string) (*axon.Application, *httptest.Server) {
		cfgPath := testConfig(t, mr.Addr())
		app, err := bootstrap.Bootstrap(bootstrap.Options{
			Name: name, Version: "0.0.0", ConfigPath: cfgPath,
			Configure: func(cfg *config.Config) error {
				cfg.App.Name = name
				return nil
			},
			Providers: []axon.Provider{func(a *axon.Application) error {
				a.Router().Upgrade("/ws", func(c *router.Context, conn *websocket.Connection) {})
				return nil
			}},
		})
		if err != nil {
			t.Fatalf("Bootstrap %s: %v", name, err)
		}
		return app, httptest.NewServer(app.Router().Handler())
	}
	appA, srvA := start("app-a")
	defer appA.Close()
	defer srvA.Close()
	appB, srvB := start("app-b")
	defer appB.Close()
	defer srvB.Close()

	dialApp := func(s *httptest.Server, app *axon.Application) *gorilla.Conn {
		url := "ws" + strings.TrimPrefix(s.URL, "http") + "/ws"
		c, _, err := gorilla.DefaultDialer.Dial(url, nil)
		if err != nil {
			t.Fatalf("dial %s: %v", url, err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for app.WebSocket().ConnCount() == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if app.WebSocket().ConnCount() != 1 {
			t.Fatalf("app websocket connection not registered")
		}
		return c
	}
	cA := dialApp(srvA, appA)
	defer cA.Close()
	cB := dialApp(srvB, appB)
	defer cB.Close()

	appA.WebSocket().Broadcast([]byte("only-a"))
	_ = cA.SetReadDeadline(time.Now().Add(time.Second))
	_, data, err := cA.ReadMessage()
	if err != nil || string(data) != "only-a" {
		t.Fatalf("client A read = %q, %v", data, err)
	}
	_ = cB.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if _, data, err := cB.ReadMessage(); err == nil {
		t.Fatalf("client B received cross-application message %q", data)
	}
}

func TestBootstrapProviderMailerOverrideReachesNotifier(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	rec := &recordingMailer{}
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.SetMailer(rec)
			a.Router().GET("/notify", func(c *router.Context) {
				if err := a.Notifier().Send(c.Request.Context(), bootstrapTestNotification{}); err != nil {
					c.String(http.StatusInternalServerError, err.Error())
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

	w := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/notify", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /notify = %d %s", w.Code, w.Body.String())
	}
	if rec.calls != 1 {
		t.Fatalf("overridden mailer calls = %d, want 1", rec.calls)
	}
}

func TestBootstrapIPRateLimitRunsBeforeSessionAndCSRF(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.RateLimit = config.RateLimitConfig{
				Enabled: true, Driver: "memory", Requests: 1, Window: "1m", KeyBy: "ip",
			}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().POST("/submit", func(c *router.Context) { c.Success("ok") })
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	h := app.Router().Handler()

	// First POST is rejected by CSRF (403), but still consumes the IP bucket;
	// the second request must be throttled (429) before Session/CSRF run.
	for i, want := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/submit", nil))
		if w.Code != want {
			t.Fatalf("request %d status = %d, want %d (body=%s)", i, w.Code, want, w.Body.String())
		}
		if i == 1 && w.Header().Get("Retry-After") == "" {
			t.Fatal("throttled response missing Retry-After")
		}
		if i == 1 && w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("throttled request created a session: %v", w.Header().Values("Set-Cookie"))
		}
	}
}
