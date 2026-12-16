package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/support"
)

func TestContextSession(t *testing.T) {
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	mgr := session.New(c, config.SessionConfig{
		CookieName: "axon_session",
		TTL:        60,
		HttpOnly:   true,
		SameSite:   "lax",
		Path:       "/",
	})

	r := newTestRouter(t)
	// Simulate what middleware.Session does before handlers (router tests
	// cannot import middleware: middleware imports router).
	install := func(ctx *Context) {
		ctx.Set(string(support.SessionKey), mgr)
	}
	r.GET("/session/set", func(ctx *Context) {
		install(ctx)
		s := ctx.Session()
		if s == nil {
			ctx.Fail(axonhttp.ErrInternal)
			return
		}
		s.Set("user", ctx.Query("u"))
		if err := mgr.Save(ctx.Context, s); err != nil {
			ctx.Fail(axonhttp.ErrInternal)
			return
		}
		ctx.Success(map[string]string{"id": s.ID()})
	})
	r.GET("/session/get", func(ctx *Context) {
		install(ctx)
		s := ctx.Session()
		if s == nil {
			ctx.Fail(axonhttp.ErrInternal)
			return
		}
		v, ok := s.Get("user")
		user, _ := v.(string)
		ctx.Success(map[string]any{"user": user, "ok": ok, "id": s.ID()})
	})
	r.GET("/session/none", func(ctx *Context) {
		ctx.Success(map[string]bool{"nil": ctx.Session() == nil})
	})

	// Request 1 creates and saves a session; the cookie is written.
	rec1 := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/session/set?u=alice", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("set status = %d, body=%s", rec1.Code, rec1.Body.String())
	}
	var ck *http.Cookie
	for _, cc := range rec1.Result().Cookies() {
		if cc.Name == "axon_session" {
			ck = cc
		}
	}
	if ck == nil || ck.Value == "" {
		t.Fatalf("session cookie not set: %v", rec1.Header().Values("Set-Cookie"))
	}

	// Request 2 carries the cookie: c.Session() resolves the same session.
	req2 := httptest.NewRequest(http.MethodGet, "/session/get", nil)
	req2.AddCookie(ck)
	rec2 := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("get status = %d, body=%s", rec2.Code, rec2.Body.String())
	}
	var body struct {
		Code int `json:"code"`
		Data struct {
			User string `json:"user"`
			OK   bool   `json:"ok"`
			ID   string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v (body=%s)", err, rec2.Body.String())
	}
	if body.Data.User != "alice" || !body.Data.OK || body.Data.ID != ck.Value {
		t.Fatalf("session data = %+v, want alice/id %q", body.Data, ck.Value)
	}

	// Without the manager in the KV, c.Session() returns nil (no panic).
	rec3 := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/session/none", nil))
	var none struct {
		Data struct {
			Nil bool `json:"nil"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec3.Body.Bytes(), &none); err != nil {
		t.Fatalf("unmarshal none: %v (body=%s)", err, rec3.Body.String())
	}
	if !none.Data.Nil {
		t.Fatal("Session() should return nil when the manager is not installed")
	}
}
