package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/session"
)

func newSessionManager(t *testing.T) *session.Manager {
	t.Helper()
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	return session.New(c, config.SessionConfig{
		CookieName: "axon_session",
		TTL:        60,
		HttpOnly:   true,
		SameSite:   "lax",
		Path:       "/",
	})
}

func TestSessionMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mgr := newSessionManager(t)
	r := router.NewRouter("")
	r.Use(middleware.Session(mgr))
	r.GET("/set", func(c *router.Context) {
		s := c.Session()
		if s == nil {
			c.String(http.StatusInternalServerError, "no session")
			return
		}
		s.Set("user", "bob")
		c.String(http.StatusOK, s.ID())
	})
	r.GET("/get", func(c *router.Context) {
		s := c.Session()
		if s == nil {
			c.String(http.StatusInternalServerError, "no session")
			return
		}
		v, _ := s.Get("user")
		user, _ := v.(string)
		c.String(http.StatusOK, user)
	})
	r.GET("/noop", func(c *router.Context) { c.String(http.StatusOK, "ok") })

	// First request has no cookie: middleware creates a session and saves it.
	rec1 := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/set", nil))
	if rec1.Code != http.StatusOK || rec1.Body.String() == "" {
		t.Fatalf("set response = %d %q", rec1.Code, rec1.Body.String())
	}
	cookies := rec1.Result().Cookies()
	var ck *http.Cookie
	for _, cc := range cookies {
		if cc.Name == "axon_session" {
			ck = cc
		}
	}
	if ck == nil || ck.Value == "" || !ck.HttpOnly {
		t.Fatalf("session cookie = %+v, parsed=%d, set-cookie=%v", ck, len(cookies), rec1.Header().Values("Set-Cookie"))
	}
	if ck.Value != rec1.Body.String() {
		t.Fatalf("cookie id = %q, handler saw id %q", ck.Value, rec1.Body.String())
	}

	// Second request carries the cookie and sees the saved value.
	req2 := httptest.NewRequest(http.MethodGet, "/get", nil)
	req2.AddCookie(ck)
	rec2 := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || rec2.Body.String() != "bob" {
		t.Fatalf("get response = %d %q, want bob", rec2.Code, rec2.Body.String())
	}
	// A loaded but unmodified session must not persist or re-emit the cookie.
	for _, ck2 := range rec2.Result().Cookies() {
		if ck2.Name == "axon_session" {
			t.Fatalf("unmodified request refreshed session cookie: %+v", ck2)
		}
	}

	// A request that never touches the session stays stateless: no session is
	// created and no cookie is emitted.
	rec3 := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/noop", nil))
	if got := rec3.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("noop request emitted session cookie: %q", got)
	}
}

type countingSessionCache struct {
	cache.CacheInterface
	sets atomic.Int64
}

func (c *countingSessionCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	c.sets.Add(1)
	return c.CacheInterface.Set(ctx, key, value, ttl)
}

func TestSessionLazyPersistenceAndTouch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	counted := &countingSessionCache{CacheInterface: base}
	mgr := session.New(counted, config.SessionConfig{
		CookieName: "axon_session", TTL: 60, HttpOnly: true, SameSite: "lax", Path: "/",
	})
	r := router.NewRouter("")
	r.Use(middleware.Session(mgr))
	r.GET("/noop", func(c *router.Context) { c.String(http.StatusOK, "ok") })
	r.GET("/touch", func(c *router.Context) {
		c.Session().Touch()
		c.String(http.StatusOK, "touched")
	})

	// No-cookie GET and 404 must not write the session store or emit a cookie.
	for _, tc := range []struct {
		path string
		code int
	}{{"/noop", http.StatusOK}, {"/missing", http.StatusNotFound}} {
		w := httptest.NewRecorder()
		r.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.code {
			t.Fatalf("GET %s = %d, want %d", tc.path, w.Code, tc.code)
		}
		if got := w.Header().Get("Set-Cookie"); got != "" {
			t.Fatalf("GET %s emitted cookie: %q", tc.path, got)
		}
	}
	if got := counted.sets.Load(); got != 0 {
		t.Fatalf("untouched requests wrote session cache %d times", got)
	}

	// Explicit Touch marks dirty, persists once, and sends the session cookie.
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/touch", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /touch = %d", w.Code)
	}
	var ck *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "axon_session" {
			ck = c
		}
	}
	if ck == nil || ck.Value == "" {
		t.Fatalf("Touch did not emit session cookie: %v", w.Header().Values("Set-Cookie"))
	}
	if got := counted.sets.Load(); got != 1 {
		t.Fatalf("Touch save count = %d, want 1", got)
	}

	// Loading the persisted session without modifying it is again read-only.
	req := httptest.NewRequest(http.MethodGet, "/noop", nil)
	req.AddCookie(ck)
	w = httptest.NewRecorder()
	r.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /noop with cookie = %d", w.Code)
	}
	if got := w.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("unmodified loaded session refreshed cookie: %q", got)
	}
	if got := counted.sets.Load(); got != 1 {
		t.Fatalf("unmodified loaded session wrote cache: sets=%d, want 1", got)
	}
}
