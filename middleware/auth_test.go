package middleware_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
)

func testGuards(t *testing.T, extra map[string]config.JWTGuardConfig) *auth.GuardRegistry {
	t.Helper()
	c, _ := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	guards := map[string]config.JWTGuardConfig{
		"default": {Secret: "0123456789abcdef0123456789abcdef", Algo: "HS256", Issuer: "axon", Audience: "app", TTL: "2h", RefreshTTL: "720h"},
	}
	for name, gc := range extra {
		guards[name] = gc
	}
	g, err := auth.NewGuardRegistry(config.JWTConfig{Default: "default", Guards: guards}, c)
	if err != nil {
		t.Fatalf("guards: %v", err)
	}
	return g
}

func TestAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	guards := testGuards(t, nil)
	r := router.NewRouter("")
	r.Use(middleware.AuthRequired(guards, ""))
	r.GET("/me", func(c *router.Context) {
		c.Success(c.Identity().UserID)
	})

	req := func(token string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		q := httptest.NewRequest("GET", "/me", nil)
		if token != "" {
			q.Header.Set("Authorization", "Bearer "+token)
		}
		r.Handler().ServeHTTP(rr, q)
		return rr
	}

	if w := req(""); w.Code != http.StatusUnauthorized {
		t.Fatalf("no token status = %d", w.Code)
	}

	access, _, _ := guards.Default().Sign(&support.Identity{UserID: "u1"})
	w := req(access)
	if w.Code != http.StatusOK {
		t.Fatalf("valid token status = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "u1") {
		t.Fatalf("body = %q", w.Body.String())
	}

	if w := req("garbage"); w.Code != http.StatusUnauthorized {
		t.Fatalf("invalid token status = %d", w.Code)
	}
}

func TestRequire(t *testing.T) {
	gin.SetMode(gin.TestMode)
	guards := testGuards(t, nil)
	c, _ := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	authz := auth.NewRBACAuthorizer(c, func(ctx context.Context, id *support.Identity) ([]string, error) {
		if id.UserID == "admin" {
			return []string{"admin:read"}, nil
		}
		return nil, nil
	}, 0, time.Minute)

	r := router.NewRouter("")
	r.SetAuthFactories(
		func(mode router.AuthMode, guard string) router.MiddlewareFunc {
			if mode == router.AuthRequired {
				return middleware.AuthRequired(guards, guard)
			}
			return nil
		},
		func(perms []string) router.MiddlewareFunc {
			return middleware.Require(authz, perms)
		},
	)
	r.GET("/admin", func(c *router.Context) { c.Success("ok") }).Auth().Perm("admin:read")

	req := func(token string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		q := httptest.NewRequest("GET", "/admin", nil)
		if token != "" {
			q.Header.Set("Authorization", "Bearer "+token)
		}
		r.Handler().ServeHTTP(rr, q)
		return rr
	}

	if w := req(""); w.Code != http.StatusUnauthorized {
		t.Fatalf("no token status = %d", w.Code)
	}
	access, _, _ := guards.Default().Sign(&support.Identity{UserID: "plain"})
	if w := req(access); w.Code != http.StatusForbidden {
		t.Fatalf("no permission status = %d", w.Code)
	}
	access, _, _ = guards.Default().Sign(&support.Identity{UserID: "admin"})
	if w := req(access); w.Code != http.StatusOK {
		t.Fatalf("admin status = %d, body=%s", w.Code, w.Body.String())
	}
}

type ctxAwareAuthorizer struct {
	check func(context.Context, *support.Identity, []string) (bool, error)
}

func (a *ctxAwareAuthorizer) Check(id *support.Identity, required []string) bool {
	ok, _ := a.check(context.Background(), id, required)
	return ok
}

func (a *ctxAwareAuthorizer) CheckContext(ctx context.Context, id *support.Identity, required []string) (bool, error) {
	return a.check(ctx, id, required)
}

func TestRequireMapsDeniedAndUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	id := &support.Identity{UserID: "u1"}
	run := func(authz auth.Authorizer, reqCtx context.Context, handlerRan *bool) *httptest.ResponseRecorder {
		r := router.NewRouter("")
		r.Use(func(c *router.Context) {
			c.Set(string(support.IdentityKey), id)
			c.Next()
		})
		r.Use(middleware.Require(authz, []string{"admin:read"}))
		r.GET("/admin", func(c *router.Context) {
			*handlerRan = true
			c.Success("ok")
		})
		req := httptest.NewRequest(http.MethodGet, "/admin", nil)
		if reqCtx != nil {
			req = req.WithContext(reqCtx)
		}
		w := httptest.NewRecorder()
		r.Handler().ServeHTTP(w, req)
		return w
	}

	t.Run("pure denial is 403", func(t *testing.T) {
		ran := false
		w := run(&ctxAwareAuthorizer{check: func(context.Context, *support.Identity, []string) (bool, error) {
			return false, nil
		}}, nil, &ran)
		if w.Code != http.StatusForbidden || ran {
			t.Fatalf("denial = %d handlerRan=%v body=%s", w.Code, ran, w.Body.String())
		}
	})

	t.Run("provider unavailable is 503 and does not leak cause", func(t *testing.T) {
		ran := false
		w := run(&ctxAwareAuthorizer{check: func(context.Context, *support.Identity, []string) (bool, error) {
			return false, fmt.Errorf("%w: provider-secret-cache-down", auth.ErrAuthorizerUnavailable)
		}}, nil, &ran)
		if w.Code != http.StatusServiceUnavailable || ran {
			t.Fatalf("unavailable = %d handlerRan=%v body=%s", w.Code, ran, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "permission check unavailable") {
			t.Fatalf("503 body = %s, want unavailable message", w.Body.String())
		}
		if strings.Contains(w.Body.String(), "provider-secret-cache-down") {
			t.Fatalf("503 body leaked underlying cause: %s", w.Body.String())
		}
	})

	t.Run("request context is passed through", func(t *testing.T) {
		type ctxKey struct{}
		var saw any
		reqCtx := context.WithValue(context.Background(), ctxKey{}, "request-value")
		ran := false
		w := run(&ctxAwareAuthorizer{check: func(ctx context.Context, _ *support.Identity, _ []string) (bool, error) {
			saw = ctx.Value(ctxKey{})
			return true, nil
		}}, reqCtx, &ran)
		if w.Code != http.StatusOK || !ran {
			t.Fatalf("allow = %d handlerRan=%v body=%s", w.Code, ran, w.Body.String())
		}
		if saw != "request-value" {
			t.Fatalf("authorizer ctx value = %v, want request-value", saw)
		}
	})

	t.Run("provider panic fails closed with 503", func(t *testing.T) {
		ran := false
		authz := auth.NewRBACAuthorizer(nil, func(context.Context, *support.Identity) ([]string, error) {
			panic("provider exploded")
		}, 0, time.Minute)
		authz.SetProviderTimeout(50 * time.Millisecond)
		w := run(authz, nil, &ran)
		if w.Code != http.StatusServiceUnavailable || ran {
			t.Fatalf("panic unavailable = %d handlerRan=%v body=%s", w.Code, ran, w.Body.String())
		}
	})
}

func TestMultiGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	guards := testGuards(t, map[string]config.JWTGuardConfig{
		"admin": {Secret: "fedcba9876543210fedcba9876543210", Algo: "HS256", Issuer: "axon-admin", Audience: "app", TTL: "2h", RefreshTTL: "720h"},
	})

	r := router.NewRouter("")
	r.SetAuthFactories(
		func(mode router.AuthMode, guard string) router.MiddlewareFunc {
			if mode == router.AuthRequired {
				return middleware.AuthRequired(guards, guard)
			}
			return nil
		},
		func(perms []string) router.MiddlewareFunc { return nil },
	)
	r.GET("/admin", func(c *router.Context) { c.Success("admin-ok") }).Auth().Guard("admin")
	r.GET("/api", func(c *router.Context) { c.Success("api-ok") }).Auth() // default guard

	req := func(path, token string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		q := httptest.NewRequest("GET", path, nil)
		if token != "" {
			q.Header.Set("Authorization", "Bearer "+token)
		}
		r.Handler().ServeHTTP(rr, q)
		return rr
	}

	adminTok, _, _ := guards.Get("admin").Sign(&support.Identity{UserID: "a1"})
	apiTok, _, _ := guards.Default().Sign(&support.Identity{UserID: "u1"})

	// admin token works on /admin but is rejected on /api (different guard)
	if w := req("/admin", adminTok); w.Code != http.StatusOK {
		t.Fatalf("admin token on /admin = %d", w.Code)
	}
	if w := req("/api", adminTok); w.Code != http.StatusUnauthorized {
		t.Fatalf("admin token on /api = %d, want 401", w.Code)
	}
	// api token works on /api but is rejected on /admin
	if w := req("/api", apiTok); w.Code != http.StatusOK {
		t.Fatalf("api token on /api = %d", w.Code)
	}
	if w := req("/admin", apiTok); w.Code != http.StatusUnauthorized {
		t.Fatalf("api token on /admin = %d, want 401", w.Code)
	}
}
