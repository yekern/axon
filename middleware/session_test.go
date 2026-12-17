package middleware_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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

type failingSessionCache struct {
	cache.CacheInterface
	readErr  atomic.Bool
	writeErr atomic.Bool
}

func (c *failingSessionCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if c.writeErr.Load() {
		return errors.New("session store write unavailable")
	}
	return c.CacheInterface.Set(ctx, key, value, ttl)
}

func (c *failingSessionCache) Get(ctx context.Context, key string) (any, bool) {
	if c.readErr.Load() {
		return nil, false
	}
	return c.CacheInterface.Get(ctx, key)
}

func (c *failingSessionCache) GetAndDelete(ctx context.Context, key string) (any, bool) {
	if c.readErr.Load() {
		return nil, false
	}
	return c.CacheInterface.GetAndDelete(ctx, key)
}

func (c *failingSessionCache) Has(ctx context.Context, key string) bool {
	if c.readErr.Load() {
		return false
	}
	return c.CacheInterface.Has(ctx, key)
}

func (c *failingSessionCache) GetWithError(ctx context.Context, key string) (any, bool, error) {
	if c.readErr.Load() {
		return nil, false, errors.New("session store read unavailable")
	}
	return cache.GetChecked(ctx, c.CacheInterface, key)
}

func (c *failingSessionCache) GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error) {
	if c.readErr.Load() {
		return nil, false, errors.New("session store read unavailable")
	}
	return cache.GetAndDeleteChecked(ctx, c.CacheInterface, key)
}

func (c *failingSessionCache) HasWithError(ctx context.Context, key string) (bool, error) {
	if c.readErr.Load() {
		return false, errors.New("session store read unavailable")
	}
	return cache.HasChecked(ctx, c.CacheInterface, key)
}

type blockingSessionWriteCache struct {
	cache.CacheInterface
}

func (c *blockingSessionWriteCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	<-ctx.Done()
	return ctx.Err()
}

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

func TestSessionMiddlewareFailsClosedWhenStoreUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	fc := &failingSessionCache{CacheInterface: base}
	mgr := session.New(fc, config.SessionConfig{
		CookieName: "axon_session", TTL: 60, HttpOnly: true, SameSite: "lax", Path: "/",
	})
	rec0 := httptest.NewRecorder()
	gc0, _ := gin.CreateTestContext(rec0)
	gc0.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	seed := mgr.From(gc0)
	seed.Set("user", "alice")
	if err := mgr.Save(gc0, seed); err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	var ck *http.Cookie
	for _, c := range rec0.Result().Cookies() {
		if c.Name == "axon_session" {
			ck = c
		}
	}
	if ck == nil {
		t.Fatal("seed request did not set session cookie")
	}

	fc.readErr.Store(true)
	handlerCalled := false
	r := router.NewRouter("")
	r.Use(middleware.Session(mgr))
	r.GET("/protected", func(c *router.Context) {
		handlerCalled = true
		c.String(http.StatusOK, "handler ran")
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.AddCookie(ck)
	r.Handler().ServeHTTP(rec, req)

	if handlerCalled {
		t.Fatal("handler executed despite session store read failure")
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body=%q)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("read failure emitted session cookie: %q", got)
	}
}

func TestSessionMiddlewareDoesNotSetCookieBeforePersistSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	fc := &failingSessionCache{CacheInterface: base}
	mgr := session.New(fc, config.SessionConfig{
		CookieName: "axon_session", TTL: 60, HttpOnly: true, SameSite: "lax", Path: "/",
	})
	r := router.NewRouter("")
	r.Use(middleware.Session(mgr))
	r.GET("/set", func(c *router.Context) {
		c.Session().Set("user", "bob")
		c.String(http.StatusOK, "stored")
	})

	fc.writeErr.Store(true)
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/set", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("write-failure status = %d, want 503 (body=%q)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("failed persistence emitted cookie: %q", got)
	}
	if strings.Contains(rec.Body.String(), "stored") {
		t.Fatalf("handler response leaked on persistence failure: %q", rec.Body.String())
	}

	fc.writeErr.Store(false)
	rec2 := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/set", nil))
	if rec2.Code != http.StatusOK || rec2.Body.String() != "stored" {
		t.Fatalf("recovered response = %d %q", rec2.Code, rec2.Body.String())
	}
	if got := rec2.Header().Get("Set-Cookie"); !strings.Contains(got, "axon_session=") {
		t.Fatalf("successful persistence did not set cookie: %q", got)
	}
}

func TestSessionMiddlewareRequestCancellationFailsClosed(t *testing.T) {
	base, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	mgr := session.New(&blockingSessionWriteCache{CacheInterface: base}, config.SessionConfig{
		CookieName: "axon_session",
		TTL:        60,
		HttpOnly:   true,
		SameSite:   "lax",
		Path:       "/",
	})
	r := router.NewRouter("")
	r.Use(middleware.Session(mgr))
	ctx, cancel := context.WithCancel(context.Background())
	r.POST("/cancel", func(c *router.Context) {
		s := c.Session()
		if s == nil {
			c.String(http.StatusInternalServerError, "no session")
			return
		}
		s.Set("k", "v")
		cancel()
		c.String(http.StatusOK, "ok")
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/cancel", nil).WithContext(ctx)
	start := time.Now()
	r.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
	for _, h := range rec.Header().Values("Set-Cookie") {
		if strings.HasPrefix(h, "axon_session=") {
			t.Fatalf("canceled session emitted cookie: %q", h)
		}
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("canceled session request took %v", elapsed)
	}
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
