package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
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
	// Middleware Save refreshes the cookie on every request (sliding TTL).
	if got := rec2.Header().Get("Set-Cookie"); !strings.Contains(got, "axon_session="+ck.Value) {
		t.Fatalf("session cookie not refreshed: %q", got)
	}

	// A request that never touches the session still gets a session created by
	// the middleware (无 cookie 则建新会话 → 请求结束 Save).
	rec3 := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/noop", nil))
	if got := rec3.Header().Get("Set-Cookie"); !strings.Contains(got, "axon_session=") {
		t.Fatalf("noop request did not create a session cookie: %q", got)
	}
}
