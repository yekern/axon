package middleware_test

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/csrf"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/session"
)

func newMethodOverrideRouter(t *testing.T) *router.Router {
	t.Helper()
	r := router.NewRouter("")
	r.UseBeforeRouting(middleware.MethodOverride())
	r.GET("/photos/:id", func(c *router.Context) { c.String(http.StatusOK, "show:"+c.Param("id")) })
	r.POST("/photos", func(c *router.Context) { c.String(http.StatusOK, "store") })
	r.DELETE("/photos/:id", func(c *router.Context) { c.String(http.StatusOK, "destroy:"+c.Param("id")) })
	r.PUT("/photos/:id", func(c *router.Context) { c.String(http.StatusOK, "put:"+c.Param("id")) })
	r.PATCH("/photos/:id", func(c *router.Context) {
		c.String(http.StatusOK, "patch:"+c.Param("id")+":"+c.PostForm("title"))
	})
	r.Resource("/articles", router.ResourceController{
		Destroy: func(c *router.Context) { c.String(http.StatusOK, "article-destroy:"+c.Param("id")) },
	})
	return r
}

func serveMethod(r *router.Router, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, req)
	return w
}

func TestMethodOverride(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := newMethodOverrideRouter(t)

	// Query-string override (POST only).
	w := serveMethod(r, httptest.NewRequest(http.MethodPost, "/photos/7?_method=DELETE", nil))
	if w.Code != http.StatusOK || w.Body.String() != "destroy:7" {
		t.Fatalf("POST ?_method=DELETE = %d %q, want destroy:7", w.Code, w.Body.String())
	}

	// URL-encoded form body override (case-insensitive value).
	form := url.Values{"_method": {"delete"}}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/photos/7", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = serveMethod(r, req)
	if w.Code != http.StatusOK || w.Body.String() != "destroy:7" {
		t.Fatalf("form _method=delete = %d %q, want destroy:7", w.Code, w.Body.String())
	}

	// PATCH via form keeps the remaining form fields readable by the handler.
	form = url.Values{"_method": {"PATCH"}, "title": {"hello"}}.Encode()
	req = httptest.NewRequest(http.MethodPost, "/photos/9", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = serveMethod(r, req)
	if w.Code != http.StatusOK || w.Body.String() != "patch:9:hello" {
		t.Fatalf("form _method=PATCH = %d %q, want patch:9:hello", w.Code, w.Body.String())
	}

	// Multipart form override.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("_method", "PATCH"); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("title", "multi"); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPost, "/photos/3", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w = serveMethod(r, req)
	if w.Code != http.StatusOK || w.Body.String() != "patch:3:multi" {
		t.Fatalf("multipart _method=PATCH = %d %q, want patch:3:multi", w.Code, w.Body.String())
	}

	// Whitelisted DELETE POST hits a Resource Destroy action.
	form = url.Values{"_method": {"DELETE"}}.Encode()
	req = httptest.NewRequest(http.MethodPost, "/articles/42", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = serveMethod(r, req)
	if w.Code != http.StatusOK || w.Body.String() != "article-destroy:42" {
		t.Fatalf("resource _method=DELETE = %d %q, want article-destroy:42", w.Code, w.Body.String())
	}

	// Non-whitelisted methods are ignored: the original POST route runs.
	for _, m := range []string{"GET", "HEAD", "OPTIONS", "POST", "CONNECT"} {
		form = url.Values{"_method": {m}}.Encode()
		req = httptest.NewRequest(http.MethodPost, "/photos", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w = serveMethod(r, req)
		if w.Code != http.StatusOK || w.Body.String() != "store" {
			t.Fatalf("_method=%s = %d %q, want POST store", m, w.Code, w.Body.String())
		}
	}

	// Query override + urlencoded body: the body is parsed while the request is
	// still POST so downstream form fields survive the rewrite.
	form = url.Values{"title": {"querybody"}}.Encode()
	req = httptest.NewRequest(http.MethodPost, "/photos/9?_method=PATCH", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = serveMethod(r, req)
	if w.Code != http.StatusOK || w.Body.String() != "patch:9:querybody" {
		t.Fatalf("query override + body = %d %q, want patch:9:querybody", w.Code, w.Body.String())
	}

	// Only POST is affected: GET with _method=DELETE still matches GET.
	w = serveMethod(r, httptest.NewRequest(http.MethodGet, "/photos/7?_method=DELETE", nil))
	if w.Code != http.StatusOK || w.Body.String() != "show:7" {
		t.Fatalf("GET ?_method=DELETE = %d %q, want show:7", w.Code, w.Body.String())
	}

	// Backward-compatible JSON body is untouched by pre-routing override.
	req = httptest.NewRequest(http.MethodPost, "/photos", strings.NewReader(`{"_method":"DELETE"}`))
	req.Header.Set("Content-Type", "application/json")
	w = serveMethod(r, req)
	if w.Code != http.StatusOK || w.Body.String() != "store" {
		t.Fatalf("JSON body = %d %q, want POST store", w.Code, w.Body.String())
	}
}

func TestMethodOverridePreservesUnmodifiedBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := router.NewRouter("")
	r.UseBeforeRouting(middleware.MethodOverride())
	var rawBody, replayBody string
	r.POST("/raw", func(c *router.Context) {
		b, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.String(http.StatusInternalServerError, err.Error())
			return
		}
		rawBody = string(b)
		if c.Request.GetBody != nil {
			rc, err := c.Request.GetBody()
			if err == nil {
				defer rc.Close()
				b2, _ := io.ReadAll(rc)
				replayBody = string(b2)
			}
		}
		c.String(http.StatusOK, "raw")
	})
	body := "foo=bar&x=1"
	req := httptest.NewRequest(http.MethodPost, "/raw", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := serveMethod(r, req)
	if w.Code != http.StatusOK || w.Body.String() != "raw" {
		t.Fatalf("POST /raw = %d %q", w.Code, w.Body.String())
	}
	if rawBody != body {
		t.Fatalf("handler saw body %q, want %q", rawBody, body)
	}
	if replayBody != body {
		t.Fatalf("GetBody replay = %q, want %q", replayBody, body)
	}
}

func TestMethodOverrideQueryTakesPrecedenceOverBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := newMethodOverrideRouter(t)
	body := url.Values{"_method": {"DELETE"}}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/photos/7?_method=PUT", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := serveMethod(r, req)
	if w.Code != http.StatusOK || w.Body.String() != "put:7" {
		t.Fatalf("query override precedence = %d %q, want put:7", w.Code, w.Body.String())
	}
}

func TestMethodOverrideMultipartDoesNotPreparseBody(t *testing.T) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("_method", "PATCH"); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("title", "multi"); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	original := append([]byte(nil), buf.Bytes()...)
	req := httptest.NewRequest(http.MethodPost, "/photos/3", bytes.NewReader(original))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	middleware.MethodOverride()(req)
	if req.Method != http.MethodPatch {
		t.Fatalf("method = %q, want PATCH", req.Method)
	}
	if req.MultipartForm != nil {
		t.Fatal("pre-routing MethodOverride called ParseMultipartForm (spooled form)")
	}
	got, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("restored body differs: got %d bytes want %d", len(got), len(original))
	}
	if req.GetBody == nil {
		t.Fatal("GetBody was not restored")
	}
	rc, err := req.GetBody()
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	replayed, _ := io.ReadAll(rc)
	if !bytes.Equal(replayed, original) {
		t.Fatal("replayed body differs from original")
	}
}

func TestMethodOverrideOversizedBodyStaysUnparsed(t *testing.T) {
	const maxBounded = 1 << 20
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("_method", "DELETE"); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("pad", strings.Repeat("x", maxBounded+128)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	original := append([]byte(nil), buf.Bytes()...)
	req := httptest.NewRequest(http.MethodPost, "/photos/7", bytes.NewReader(original))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	middleware.MethodOverride()(req)
	if req.Method != http.MethodPost {
		t.Fatalf("oversized body was overridden to %q", req.Method)
	}
	if req.MultipartForm != nil {
		t.Fatal("oversized multipart body was parsed")
	}
	got, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("oversized body was not fully restorable: got %d want %d", len(got), len(original))
	}
}

func TestMethodOverrideQueryWithCSRF(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	sm := session.New(c, config.SessionConfig{
		CookieName: "axon_session", TTL: 60, HttpOnly: true, SameSite: "lax", Path: "/",
	})
	r := router.NewRouter("")
	r.UseBeforeRouting(middleware.MethodOverride())
	r.Use(middleware.Session(sm), middleware.CSRF(config.CsrfConfig{
		Enabled: true, HeaderName: "X-CSRF-Token", FieldName: "_csrf",
		SafeMethods: []string{"GET", "HEAD", "OPTIONS", "TRACE"},
	}))
	r.GET("/token", func(ctx *router.Context) {
		s := ctx.Session()
		tok := strings.Repeat("a", 64)
		s.Set(csrf.SessionKey, tok)
		s.Set(csrf.SessionIDKey, s.ID())
		ctx.String(http.StatusOK, tok)
	})
	r.DELETE("/photos/:id", func(ctx *router.Context) {
		ctx.String(http.StatusOK, "destroy:"+ctx.Param("id"))
	})

	rec := serveMethod(r, httptest.NewRequest(http.MethodGet, "/token", nil))
	tok := rec.Body.String()
	var ck *http.Cookie
	for _, cc := range rec.Result().Cookies() {
		if cc.Name == "axon_session" {
			ck = cc
		}
	}
	if tok == "" || ck == nil {
		t.Fatalf("token/cookie: tok=%q ck=%v", tok, ck)
	}

	// POST ?_method=DELETE with the CSRF token in the urlencoded body: the body
	// must remain readable after the method rewrite.
	form := url.Values{"_csrf": {tok}}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/photos/5?_method=DELETE", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(ck)
	w := serveMethod(r, req)
	if w.Code != http.StatusOK || w.Body.String() != "destroy:5" {
		t.Fatalf("query override + CSRF = %d %q, want destroy:5", w.Code, w.Body.String())
	}
}

func TestMethodOverrideBodyLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := newMethodOverrideRouter(t)
	r.SetMaxBodyBytes(64)

	// Known-length oversized body is rejected with 413 before any parsing.
	form := url.Values{"_method": {"DELETE"}, "pad": {strings.Repeat("x", 256)}}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/photos/7", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := serveMethod(r, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized precondition = %d %q, want 413", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "destroy") {
		t.Fatalf("oversized request reached handler: %q", w.Body.String())
	}

	// Chunked (unknown-length) oversized multipart body is bounded by
	// MaxBytesReader: the pre-routing parse stops instead of reading it all.
	r2 := newMethodOverrideRouter(t)
	r2.SetMaxBodyBytes(64)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("_method", "DELETE"); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("pad", strings.Repeat("x", 4096)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPost, "/photos/7", &buf)
	req.ContentLength = -1 // simulate chunked/unknown length
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w = serveMethod(r2, req)
	// No POST route matches after override parsing fails; the important part is
	// that the request is not fulfilled as DELETE and no unbounded read occurs.
	if w.Code == http.StatusOK && strings.Contains(w.Body.String(), "destroy") {
		t.Fatalf("oversized chunked request was overridden: %d %q", w.Code, w.Body.String())
	}
}
