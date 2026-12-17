package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/cookie"
	"github.com/yekern/axon/support"
)

func TestContextCookies(t *testing.T) {
	mgr := cookie.New(config.CookieConfig{Path: "/", HttpOnly: true, SameSite: "lax"}, nil)
	r := newTestRouter(t)
	r.SetServices(func(c *Context) {
		c.Set(string(support.CookieKey), mgr)
	})
	r.GET("/cookie/set", func(c *Context) {
		if c.Cookies() == nil {
			t.Fatal("Cookies() = nil")
		}
		if err := c.Cookies().Set(c.Context, "pref", c.Query("v"), cookie.WithMaxAge(60)); err != nil {
			t.Fatalf("Set: %v", err)
		}
		c.Success(nil)
	})
	r.GET("/cookie/get", func(c *Context) {
		v, ok := c.Cookies().Get(c.Context, "pref")
		c.Success(map[string]any{"v": v, "ok": ok})
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/cookie/set?v=dark", nil)
	r.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("set status = %d body=%s", rec.Code, rec.Body.String())
	}
	var set *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "pref" {
			set = ck
		}
	}
	if set == nil || set.Value != "dark" || set.MaxAge != 60 {
		t.Fatalf("Set-Cookie = %v", rec.Header().Values("Set-Cookie"))
	}
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/cookie/get", nil)
	req2.AddCookie(set)
	r.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"v":"dark"`) || !strings.Contains(rec2.Body.String(), `"ok":true`) {
		t.Fatalf("get response = %d %s", rec2.Code, rec2.Body.String())
	}

	// Without injection, Cookies() returns nil.
	rNil := newTestRouter(t)
	rNil.GET("/none", func(c *Context) {
		c.Success(map[string]bool{"nil": c.Cookies() == nil})
	})
	wNil := doRequest(t, rNil, http.MethodGet, "/none")
	if wNil.Code != http.StatusOK || !strings.Contains(wNil.Body.String(), `"nil":true`) {
		t.Fatalf("nil manager response = %d %s", wNil.Code, wNil.Body.String())
	}
}
