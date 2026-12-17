package middleware_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/support"
	"github.com/yekern/axon/view"
)

func csrfTestConfig() config.CsrfConfig {
	return config.CsrfConfig{
		Enabled:     true,
		HeaderName:  "X-CSRF-Token",
		FieldName:   "_csrf",
		SafeMethods: []string{"GET", "HEAD", "OPTIONS", "TRACE"},
	}
}

func newCSRFRouter(t *testing.T, cfg config.CsrfConfig) *router.Router {
	t.Helper()
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	sm := session.New(c, config.SessionConfig{
		CookieName: "axon_session",
		TTL:        60,
		HttpOnly:   true,
		SameSite:   "lax",
		Path:       "/",
	})
	viewDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(viewDir, "token.html"), []byte(`{{csrf}}`), 0o644); err != nil {
		t.Fatalf("write token view: %v", err)
	}
	renderer, err := view.New(viewDir, nil)
	if err != nil {
		t.Fatalf("view.New: %v", err)
	}
	r := router.NewRouter("")
	r.SetServices(func(ctx *router.Context) {
		ctx.Set(support.ViewKey, renderer)
	})
	r.Use(middleware.Session(sm), middleware.CSRF(cfg))
	r.GET("/token", func(ctx *router.Context) {
		ctx.Render("token", nil)
	})
	r.POST("/submit", func(ctx *router.Context) { ctx.String(http.StatusOK, "ok") })
	r.POST("/callback", func(ctx *router.Context) { ctx.String(http.StatusOK, "callback") }).NoCSRF()
	r.GET("/regen", func(ctx *router.Context) {
		if err := ctx.Session().Regenerate(); err != nil {
			ctx.Fail(axonhttp.ErrInternal)
			return
		}
		ctx.String(http.StatusOK, ctx.Session().ID())
	})
	return r
}

func getSessionCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == "axon_session" {
			return c
		}
	}
	return nil
}

func doCSRF(r *router.Router, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, req)
	return w
}

func envelopeCode(t *testing.T, rec *httptest.ResponseRecorder) int {
	t.Helper()
	var body struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal envelope %q: %v", rec.Body.String(), err)
	}
	return body.Code
}

func TestCSRFExempt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := newCSRFRouter(t, csrfTestConfig())

	// Safe GET creates the session cookie and a CSRF token without any token.
	rec := doCSRF(r, httptest.NewRequest(http.MethodGet, "/token", nil))
	if rec.Code != http.StatusOK || len(rec.Body.String()) != 64 {
		t.Fatalf("GET /token = %d %q, want 200 + 64-char token", rec.Code, rec.Body.String())
	}
	token := rec.Body.String()
	ck := getSessionCookie(rec)
	if ck == nil || ck.Value == "" {
		t.Fatal("GET /token did not set a session cookie")
	}

	// Unsafe POST without a token -> 403.
	req := httptest.NewRequest(http.MethodPost, "/submit", nil)
	req.AddCookie(ck)
	rec = doCSRF(r, req)
	if rec.Code != http.StatusForbidden || envelopeCode(t, rec) != axonhttp.ErrForbidden.Code {
		t.Fatalf("POST without token = %d %s, want 403/%d", rec.Code, rec.Body.String(), axonhttp.ErrForbidden.Code)
	}

	// Wrong token -> 403.
	req = httptest.NewRequest(http.MethodPost, "/submit", nil)
	req.AddCookie(ck)
	req.Header.Set("X-CSRF-Token", strings.Repeat("0", 64))
	rec = doCSRF(r, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST wrong token = %d, want 403", rec.Code)
	}

	// Correct header token -> passes.
	req = httptest.NewRequest(http.MethodPost, "/submit", nil)
	req.AddCookie(ck)
	req.Header.Set("X-CSRF-Token", token)
	rec = doCSRF(r, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("POST header token = %d %q, want 200 ok", rec.Code, rec.Body.String())
	}

	// Correct form field token -> passes.
	form := url.Values{"_csrf": {token}}.Encode()
	req = httptest.NewRequest(http.MethodPost, "/submit", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(ck)
	rec = doCSRF(r, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("POST form token = %d %q, want 200 ok", rec.Code, rec.Body.String())
	}

	// Bearer Authorization header is exempt from CSRF.
	for _, withCookie := range []bool{true, false} {
		req = httptest.NewRequest(http.MethodPost, "/submit", nil)
		if withCookie {
			req.AddCookie(ck)
		}
		req.Header.Set("Authorization", "Bearer some.jwt.token")
		rec = doCSRF(r, req)
		if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
			t.Fatalf("POST bearer (cookie=%v) = %d %q, want 200 ok", withCookie, rec.Code, rec.Body.String())
		}
	}

	// Non-Bearer Authorization does not exempt.
	req = httptest.NewRequest(http.MethodPost, "/submit", nil)
	req.AddCookie(ck)
	req.Header.Set("Authorization", "Basic dXNlcjpwYXNz")
	rec = doCSRF(r, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST non-bearer auth = %d, want 403", rec.Code)
	}
}

func TestCSRFSafeRequestsStayStateless(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := newCSRFRouter(t, csrfTestConfig())
	r.GET("/api/ping", func(ctx *router.Context) { ctx.String(http.StatusOK, "pong") })

	// Safe API GET and 404 do not create a session or emit a cookie.
	for _, tc := range []struct {
		path string
		code int
	}{{"/api/ping", http.StatusOK}, {"/missing", http.StatusNotFound}} {
		w := doCSRF(r, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.code {
			t.Fatalf("GET %s = %d, want %d", tc.path, w.Code, tc.code)
		}
		if got := w.Header().Get("Set-Cookie"); got != "" {
			t.Fatalf("GET %s emitted session cookie %q", tc.path, got)
		}
	}

	// Unsafe request without cookie/session fails closed without creating one.
	w := doCSRF(r, httptest.NewRequest(http.MethodPost, "/submit", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("POST /submit without session = %d, want 403", w.Code)
	}
	if got := w.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("rejected unsafe request created session cookie: %q", got)
	}
}

func TestCSRFNoCSRF(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := newCSRFRouter(t, csrfTestConfig())

	// Seed a session/token so the request looks like a normal browser request.
	rec := doCSRF(r, httptest.NewRequest(http.MethodGet, "/token", nil))
	ck := getSessionCookie(rec)
	if ck == nil {
		t.Fatal("no session cookie")
	}

	// Route marked .NoCSRF() skips token verification.
	req := httptest.NewRequest(http.MethodPost, "/callback", nil)
	req.AddCookie(ck)
	rec = doCSRF(r, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "callback" {
		t.Fatalf("NoCSRF route = %d %q, want 200 callback", rec.Code, rec.Body.String())
	}

	// A non-opted route in the same router still enforces CSRF.
	req = httptest.NewRequest(http.MethodPost, "/submit", nil)
	req.AddCookie(ck)
	rec = doCSRF(r, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-NoCSRF route = %d, want 403", rec.Code)
	}

	// Even without the Session middleware: NoCSRF callback passes, while an
	// unsafe route fails closed (no session to hold a token).
	r2 := router.NewRouter("")
	r2.Use(middleware.CSRF(csrfTestConfig()))
	r2.POST("/callback", func(ctx *router.Context) { ctx.String(http.StatusOK, "callback") }).NoCSRF()
	r2.POST("/submit", func(ctx *router.Context) { ctx.String(http.StatusOK, "ok") })
	rec = doCSRF(r2, httptest.NewRequest(http.MethodPost, "/callback", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("NoCSRF without session middleware = %d, want 200", rec.Code)
	}
	rec = doCSRF(r2, httptest.NewRequest(http.MethodPost, "/submit", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unsafe without session middleware = %d, want 403 (fail closed)", rec.Code)
	}
}

func TestCSRFRotate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := newCSRFRouter(t, csrfTestConfig())

	rec := doCSRF(r, httptest.NewRequest(http.MethodGet, "/token", nil))
	token1 := rec.Body.String()
	ck1 := getSessionCookie(rec)
	if token1 == "" || ck1 == nil {
		t.Fatal("initial token/cookie missing")
	}

	// Stable across requests with the same session.
	req := httptest.NewRequest(http.MethodGet, "/token", nil)
	req.AddCookie(ck1)
	rec = doCSRF(r, req)
	if rec.Body.String() != token1 {
		t.Fatalf("token changed without regeneration: %q -> %q", token1, rec.Body.String())
	}

	// Regenerate the session (e.g. after login), producing a new cookie.
	req = httptest.NewRequest(http.MethodGet, "/regen", nil)
	req.AddCookie(ck1)
	rec = doCSRF(r, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("regen = %d %s", rec.Code, rec.Body.String())
	}
	ck2 := getSessionCookie(rec)
	if ck2 == nil || ck2.Value == ck1.Value {
		t.Fatalf("regen did not rotate session cookie: %+v", ck2)
	}

	// Next GET rotates the CSRF token (bound to the session ID).
	req = httptest.NewRequest(http.MethodGet, "/token", nil)
	req.AddCookie(ck2)
	rec = doCSRF(r, req)
	token2 := rec.Body.String()
	if token2 == "" || token2 == token1 {
		t.Fatalf("CSRF token not rotated after Regenerate: %q", token2)
	}

	// Old token is rejected; new token passes.
	req = httptest.NewRequest(http.MethodPost, "/submit", nil)
	req.AddCookie(ck2)
	req.Header.Set("X-CSRF-Token", token1)
	if rec = doCSRF(r, req); rec.Code != http.StatusForbidden {
		t.Fatalf("old token after regenerate = %d, want 403", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/submit", nil)
	req.AddCookie(ck2)
	req.Header.Set("X-CSRF-Token", token2)
	if rec = doCSRF(r, req); rec.Code != http.StatusOK {
		t.Fatalf("new token after regenerate = %d %q, want 200", rec.Code, rec.Body.String())
	}
}
