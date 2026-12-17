package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
)

type countingAuthorizer struct {
	calls atomic.Int32
	allow bool
}

func (c *countingAuthorizer) Check(_ *support.Identity, required []string) bool {
	c.calls.Add(1)
	return c.allow
}

func TestRequireCachesEachPermissionAndAbortOnFalse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	authz := &countingAuthorizer{allow: true}
	r := router.NewRouter("")
	r.Use(func(c *router.Context) {
		c.Set(support.IdentityKey, &support.Identity{UserID: "u1"})
		c.Next()
	})
	r.Use(middleware.Require(authz, []string{"a", "b"}))
	r.Use(middleware.Require(authz, []string{"b"}))
	r.GET("/scope", func(c *router.Context) { c.Success("ok") })
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/scope", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	if got := authz.calls.Load(); got != 1 {
		t.Fatalf("authorizer calls = %d, want 1 (second Require should hit per-permission scope cache)", got)
	}

	// AuthRequired must abort when a custom failure callback returns false
	// without calling Abort itself.
	guards := testGuards(t, nil)
	r2 := router.NewRouter("")
	var handled atomic.Bool
	cb := middleware.AuthRequired(guards, "", func(c *router.Context) bool {
		c.String(http.StatusTooManyRequests, "limited")
		return false
	})
	r2.Use(cb)
	r2.GET("/protected", func(c *router.Context) { handled.Store(true) })
	w2 := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer bogus")
	r2.Handler().ServeHTTP(w2, req)
	if handled.Load() {
		t.Fatal("handler ran after AuthRequired onFailure returned false")
	}
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", w2.Code)
	}
}

var _ auth.Authorizer = (*countingAuthorizer)(nil)
