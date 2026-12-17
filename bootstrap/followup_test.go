package bootstrap_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
)

func TestBootstrapRejectsDuplicateRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/dup", func(c *router.Context) { c.Success("1") }).Name("first")
			a.Router().GET("/dup", func(c *router.Context) { c.Success("2") }).Name("second")
			return nil
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "duplicate route") {
		t.Fatalf("Bootstrap error = %v, want duplicate route error", err)
	}
	bootstrap.RunCloseHooks()
}

func TestBootstrapUserRateLimitCoversAuthFailures(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.RateLimit = config.RateLimitConfig{
				Enabled: true, Driver: "memory", Requests: 1, Window: "1m", KeyBy: "user",
			}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/me", func(c *router.Context) {
				c.Success(c.Identity().UserID)
			}).Auth()
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	h := app.Router().Handler()

	// Missing token on a protected route: first failure 401, second 429 via
	// the IP fallback bucket shared with anonymous traffic.
	for i, want := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/me", nil))
		if w.Code != want {
			t.Fatalf("anonymous request %d = %d, want %d (body=%s)", i, w.Code, want, w.Body.String())
		}
	}

	// Authenticated requests use the user bucket, not the IP fallback bucket.
	access, _, err := app.JWT().Default().Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	for i, want := range []int{http.StatusOK, http.StatusTooManyRequests} {
		req := httptest.NewRequest(http.MethodGet, "/me", nil)
		req.Header.Set("Authorization", "Bearer "+access)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("authenticated request %d = %d, want %d (body=%s)", i, w.Code, want, w.Body.String())
		}
	}
}

func TestBootstrapUserRateLimitRunsAfterCSRFForAuthRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.RateLimit = config.RateLimitConfig{
				Enabled: true, Driver: "memory", Requests: 1, Window: "1m", KeyBy: "user",
			}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().POST("/api/protected", func(c *router.Context) {
				c.Success(c.Identity().UserID)
			}).Auth()
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	h := app.Router().Handler()
	// Missing bearer token on an unsafe .Auth() route must reach AuthRequired
	// (401) and the user/ip-fallback limiter (429) instead of CSRF 403.
	for i, want := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/protected", nil))
		if w.Code != want {
			t.Fatalf("unsafe protected request %d = %d, want %d (body=%s)", i, w.Code, want, w.Body.String())
		}
	}
}

type countingCache struct {
	cache.CacheInterface
	mu   sync.Mutex
	sets int
}

func (c *countingCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	c.mu.Lock()
	c.sets++
	c.mu.Unlock()
	return c.CacheInterface.Set(ctx, key, value, ttl)
}

func (c *countingCache) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sets
}

type captureQueue struct {
	mu  sync.Mutex
	msg *queue.Message
}

func (q *captureQueue) Publish(_ context.Context, _ string, msg *queue.Message, _ ...queue.PublishOption) error {
	q.mu.Lock()
	q.msg = msg
	q.mu.Unlock()
	return nil
}

func (q *captureQueue) Consume(context.Context, string, string, queue.Handler, ...queue.ConsumeOption) error {
	return nil
}

func (q *captureQueue) Close() error { return nil }

func (q *captureQueue) last() *queue.Message {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.msg
}

func TestBootstrapSetCachePreservesExplicitNotifierDedup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	customBase, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	custom := &countingCache{CacheInterface: customBase}
	replacementBase, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	replacement := &countingCache{CacheInterface: replacementBase}
	rec := &recordingMailer{}
	cq := &captureQueue{}
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			if err := a.SetMailer(rec); err != nil {
				return fmt.Errorf("provider SetMailer: %w", err)
			}
			if err := a.SetQueue(cq); err != nil {
				return fmt.Errorf("provider SetQueue: %w", err)
			}
			a.Notifier().SetDedupStore(custom, time.Hour)
			if err := a.SetCache(replacement); err != nil {
				return fmt.Errorf("provider SetCache: %w", err)
			}
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()

	ctx := context.Background()
	if err := app.Notifier().SendAsync(ctx, bootstrapTestNotification{}); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}
	msg := cq.last()
	if msg == nil {
		t.Fatal("SendAsync did not publish a message")
	}
	if err := app.Notifier().Handle(ctx, msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	key := cache.KeyPrefixNotification + "delivered:" + msg.ID + ":mail"
	if !custom.Has(ctx, key) {
		t.Fatal("explicit provider dedup cache was not used")
	}
	if replacement.Has(ctx, key) {
		t.Fatal("SetCache overwrote explicit notifier dedup store")
	}
}

func TestBootstrapSetCacheAppliesDefaultNotifierDedup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	defaultBase, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	recCache := &countingCache{CacheInterface: defaultBase}
	rec := &recordingMailer{}
	cq := &captureQueue{}
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			if err := a.SetMailer(rec); err != nil {
				return err
			}
			if err := a.SetQueue(cq); err != nil {
				return err
			}
			return a.SetCache(recCache)
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	ctx := context.Background()
	if err := app.Notifier().SendAsync(ctx, bootstrapTestNotification{}); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}
	msg := cq.last()
	if msg == nil {
		t.Fatal("SendAsync did not publish a message")
	}
	if err := app.Notifier().Handle(ctx, msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	key := cache.KeyPrefixNotification + "delivered:" + msg.ID + ":mail"
	if !recCache.Has(ctx, key) {
		t.Fatal("SetCache did not supply default notifier dedup cache")
	}
}

func TestBootstrapSetCachePropagatesToBuiltComponents(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	wrapped, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	rec := &countingCache{CacheInterface: wrapped}
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.SetCache(rec)
			a.Router().GET("/sess", func(c *router.Context) {
				c.Session().Set("k", "v")
				c.Success("ok")
			})
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()

	ctx := context.Background()
	// captcha writes challenges through the overridden cache.
	before := rec.count()
	if _, _, err := app.Captcha().Generate(ctx); err != nil {
		t.Fatalf("Captcha.Generate: %v", err)
	}
	if rec.count() <= before {
		t.Fatal("captcha did not write to overridden cache")
	}
	// JWT Sign persists the refresh token through the overridden cache.
	before = rec.count()
	if _, _, err := app.JWT().Default().Sign(&support.Identity{UserID: "u1"}); err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if rec.count() <= before {
		t.Fatal("JWT refresh token did not write to overridden cache")
	}
	// The global session middleware resolves app.Session(), which was rebound.
	before = rec.count()
	w := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sess", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /sess = %d %s", w.Code, w.Body.String())
	}
	if rec.count() <= before {
		t.Fatal("session did not write to overridden cache")
	}
}

func TestBootstrapRejectsRawProtectedRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/raw-admin", func(c *router.Context) { c.Success("leak") }).Auth().Raw()
			return nil
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "raw route") {
		t.Fatalf("Bootstrap error = %v, want raw route contract error", err)
	}
	bootstrap.RunCloseHooks()
}

func TestBootstrapResourceUpdateBuildsAtStartup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().Resource("/photos", router.ResourceController{
				Update: func(c *router.Context) { c.String(http.StatusOK, "update:"+c.Param("id")) },
			}).NoCSRF()
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap Resource: %v", err)
	}
	defer app.Close()
	names := map[string]string{}
	for _, rt := range app.Router().Routes() {
		if rt.Path == "/photos/:id" && (rt.Method == http.MethodPut || rt.Method == http.MethodPatch) {
			names[rt.Method] = rt.Name
		}
	}
	if names[http.MethodPut] != "photos.update" || names[http.MethodPatch] != "photos.patch" {
		t.Fatalf("resource update names = %v, want PUT photos.update / PATCH photos.patch", names)
	}
	h := app.Router().Handler()
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/photos/42", nil))
		if w.Code != http.StatusOK || w.Body.String() != "update:42" {
			t.Fatalf("%s /photos/42 = %d %q", method, w.Code, w.Body.String())
		}
	}
}

func TestBootstrapRejectsGinRouteConflict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/users/:id", func(c *router.Context) { c.Status(http.StatusOK) })
			a.Router().GET("/users/:name", func(c *router.Context) { c.Status(http.StatusOK) })
			return nil
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "build routes") {
		t.Fatalf("Bootstrap error = %v, want gin route conflict error", err)
	}
	bootstrap.RunCloseHooks()
}

func TestBootstrapEarlyHandlerDoesNotLoseFinalizedRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	var early http.Handler
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			early = a.Router().Handler() // must not freeze the route set here
			a.Router().GET("/late", func(c *router.Context) { c.String(http.StatusOK, "late") })
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer app.Close()
	for _, path := range []string{"/late", "/healthz"} {
		w := httptest.NewRecorder()
		early.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("early Handler GET %s = %d %s, want 200", path, w.Code, w.Body.String())
		}
	}
}

func TestBootstrapUserRateLimitCoversCSRFRejections(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.RateLimit = config.RateLimitConfig{
				Enabled: true, Driver: "memory", Requests: 1, Window: "1m", KeyBy: "user",
			}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().POST("/csrf", func(c *router.Context) { c.Success("ok") })
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	h := app.Router().Handler()
	for i, want := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/csrf", nil))
		if w.Code != want {
			t.Fatalf("CSRF rejection %d = %d, want %d (body=%s)", i, w.Code, want, w.Body.String())
		}
		if i == 1 && w.Header().Get("Retry-After") == "" {
			t.Fatal("throttled CSRF rejection missing Retry-After")
		}
		if i == 0 && w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("rejected CSRF request created session cookie: %v", w.Header().Values("Set-Cookie"))
		}
	}
}

func TestBootstrapUserRateLimitCoversPermissionFailures(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.RateLimit = config.RateLimitConfig{
				Enabled: true, Driver: "memory", Requests: 1, Window: "1m", KeyBy: "user",
			}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.SetAuthorizer(auth.NewRBACAuthorizer(a.Cache(), func(context.Context, *support.Identity) ([]string, error) {
				return nil, nil
			}, 0, time.Minute))
			a.Router().GET("/admin", func(c *router.Context) { c.Success("admin") }).Auth().Perm("admin")
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	access, _, err := app.JWT().Default().Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	h := app.Router().Handler()
	for i, want := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		req := httptest.NewRequest(http.MethodGet, "/admin", nil)
		req.Header.Set("Authorization", "Bearer "+access)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("permission rejection %d = %d, want %d (body=%s)", i, w.Code, want, w.Body.String())
		}
		if i == 1 && w.Header().Get("Retry-After") == "" {
			t.Fatal("throttled permission rejection missing Retry-After")
		}
	}
}

func TestBootstrapUserRateLimitCoversPayloadTooLarge(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.Server.MaxBodyBytes = 8
			cfg.RateLimit = config.RateLimitConfig{
				Enabled: true, Driver: "memory", Requests: 1, Window: "1m", KeyBy: "user",
			}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().POST("/upload", func(c *router.Context) { c.Success("ok") }).NoCSRF()
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	h := app.Router().Handler()
	for i, want := range []int{http.StatusRequestEntityTooLarge, http.StatusTooManyRequests} {
		req := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(strings.Repeat("a", 20)))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("payload rejection %d = %d, want %d (body=%s)", i, w.Code, want, w.Body.String())
		}
		if i == 1 && w.Header().Get("Retry-After") == "" {
			t.Fatal("throttled payload rejection missing Retry-After")
		}
	}
}

func TestBootstrapUserRateLimitIsolatesGuardAndTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.RateLimit = config.RateLimitConfig{
				Enabled: true, Driver: "memory", Requests: 1, Window: "1m", KeyBy: "user",
			}
			if cfg.JWT.Guards == nil {
				cfg.JWT.Guards = map[string]config.JWTGuardConfig{}
			}
			cfg.JWT.Guards["admin"] = config.JWTGuardConfig{Secret: "fedcba9876543210fedcba9876543210"}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/default", func(c *router.Context) { c.Success(c.Identity().UserID) }).Auth()
			a.Router().GET("/admin", func(c *router.Context) { c.Success(c.Identity().UserID) }).Guard("admin").Auth()
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	h := app.Router().Handler()
	signDefault := func(id *support.Identity) string {
		token, _, err := app.JWT().Default().Sign(id)
		if err != nil {
			t.Fatalf("Sign: %v", err)
		}
		return token
	}
	get := func(path, token string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}

	defaultToken := signDefault(&support.Identity{UserID: "u1"})
	if code := get("/default", defaultToken); code != http.StatusOK {
		t.Fatalf("default token first = %d, want 200", code)
	}
	if code := get("/default", defaultToken); code != http.StatusTooManyRequests {
		t.Fatalf("default token second = %d, want 429", code)
	}
	adminToken, _, err := app.JWT().Get("admin").Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatalf("sign admin: %v", err)
	}
	if code := get("/admin", adminToken); code != http.StatusOK {
		t.Fatalf("admin guard with same UserID = %d, want 200 (separate bucket)", code)
	}
	if code := get("/admin", adminToken); code != http.StatusTooManyRequests {
		t.Fatalf("admin guard second = %d, want 429", code)
	}
	tenantA := signDefault(&support.Identity{UserID: "u1", TenantID: "tenant-a"})
	tenantB := signDefault(&support.Identity{UserID: "u1", TenantID: "tenant-b"})
	if code := get("/default", tenantA); code != http.StatusOK {
		t.Fatalf("tenant-a first = %d, want 200", code)
	}
	if code := get("/default", tenantA); code != http.StatusTooManyRequests {
		t.Fatalf("tenant-a second = %d, want 429", code)
	}
	if code := get("/default", tenantB); code != http.StatusOK {
		t.Fatalf("tenant-b with same UserID = %d, want 200 (separate bucket)", code)
	}
}

func TestBootstrapUserRateLimitFailsClosedWhenRedisDown(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.RateLimit = config.RateLimitConfig{
				Enabled: true, Driver: "redis", Requests: 5, Window: "1m", KeyBy: "user",
			}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/me", func(c *router.Context) { c.Success(c.Identity().UserID) }).Auth()
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	access, _, err := app.JWT().Default().Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	h := app.Router().Handler()
	mr.Close()

	// Missing token on a protected route: auth fallback limiter fails closed.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/me", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("anonymous protected route with Redis down = %d, want 503", w.Code)
	}
	// Valid token reaches the post-auth user limiter, which also fails closed.
	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("authenticated protected route with Redis down = %d, want 503", w.Code)
	}
}
