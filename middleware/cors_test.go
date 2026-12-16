package middleware_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
)

func doRequest(t *testing.T, r *router.Router, method, path string, header http.Header, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, req)
	return w
}

func TestCORS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := config.CorsConfig{
		AllowedOrigins: []string{"https://app.example.com"},
		AllowedMethods: []string{"GET", "POST"},
		AllowedHeaders: []string{"Authorization", "Content-Type"},
		MaxAge:         3600,
	}
	r := router.NewRouter("")
	r.Use(middleware.CORS(cfg))
	r.GET("/x", func(c *router.Context) { c.Success("ok") })

	// allowed origin → header set
	w := doRequest(t, r, "GET", "/x", http.Header{"Origin": {"https://app.example.com"}}, "")
	if w.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Fatalf("allow-origin = %q", w.Header().Get("Access-Control-Allow-Origin"))
	}

	// preflight → 204 + allow methods/headers/max-age
	w = doRequest(t, r, "OPTIONS", "/x", http.Header{
		"Origin":                        {"https://app.example.com"},
		"Access-Control-Request-Method": {"POST"},
	}, "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d", w.Code)
	}
	if !strings.Contains(w.Header().Get("Access-Control-Allow-Methods"), "POST") {
		t.Fatalf("allow-methods = %q", w.Header().Get("Access-Control-Allow-Methods"))
	}
	if !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("allow-headers = %q", w.Header().Get("Access-Control-Allow-Headers"))
	}
	if w.Header().Get("Access-Control-Max-Age") != "3600" {
		t.Fatalf("max-age = %q", w.Header().Get("Access-Control-Max-Age"))
	}

	// disallowed origin → no CORS headers
	w = doRequest(t, r, "GET", "/x", http.Header{"Origin": {"https://evil.example.com"}}, "")
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("disallowed origin got CORS header: %q", w.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestCORSAllowAll(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := router.NewRouter("")
	r.Use(middleware.CORS(config.CorsConfig{AllowedOrigins: []string{"*"}}))
	r.GET("/x", func(c *router.Context) { c.Success("ok") })

	w := doRequest(t, r, "GET", "/x", http.Header{"Origin": {"https://any.example.com"}}, "")
	if w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("allow-all origin = %q", w.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestBodyLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := router.NewRouter("")
	r.Use(middleware.BodyLimit(10))
	r.POST("/x", func(c *router.Context) { c.Success("ok") })

	if w := doRequest(t, r, "POST", "/x", nil, strings.Repeat("a", 20)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", w.Code)
	}
	if w := doRequest(t, r, "POST", "/x", nil, "small"); w.Code != http.StatusOK {
		t.Fatalf("within-limit status = %d", w.Code)
	}
}

func TestRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := config.RateLimitConfig{Enabled: true, Driver: "memory", Requests: 2, Window: "1m", KeyBy: "ip"}
	r := router.NewRouter("")
	rl, err := middleware.RateLimit(cfg, nil)
	if err != nil {
		t.Fatalf("RateLimit: %v", err)
	}
	r.Use(rl)
	r.GET("/x", func(c *router.Context) { c.Success("ok") })

	for i := 0; i < 2; i++ {
		if w := doRequest(t, r, "GET", "/x", nil, ""); w.Code != http.StatusOK {
			t.Fatalf("request %d status = %d", i, w.Code)
		}
	}
	w := doRequest(t, r, "GET", "/x", nil, "")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("missing Retry-After header")
	}
}
