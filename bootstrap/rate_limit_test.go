package bootstrap_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
)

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
	azCache, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.RateLimit = config.RateLimitConfig{
				Enabled: true, Driver: "memory", Requests: 1, Window: "1m", KeyBy: "user",
			}
			return nil
		},
		Authorizer: auth.NewRBACAuthorizer(azCache, func(context.Context, *support.Identity) ([]string, error) {
			return nil, nil
		}, 0, time.Minute),
		Providers: []axon.Provider{func(a *axon.Application) error {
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
