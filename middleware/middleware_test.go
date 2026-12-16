package middleware_test

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/middleware"
)

func TestRequestID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RequestID())

	var ctxID string
	r.GET("/x", func(c *gin.Context) {
		ctxID = logger.FromRequestID(c.Request.Context())
		c.String(200, "ok")
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("X-Request-ID", "abc-123")
	r.ServeHTTP(w, req)

	if ctxID != "abc-123" {
		t.Fatalf("request context id = %q, want abc-123", ctxID)
	}
	if got := w.Header().Get("X-Request-ID"); got != "abc-123" {
		t.Fatalf("response X-Request-ID = %q, want abc-123", got)
	}
}

func TestRequestIDGenerated(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RequestID())
	r.GET("/x", func(c *gin.Context) { c.String(200, "ok") })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/x", nil))
	if got := w.Header().Get("X-Request-ID"); got == "" {
		t.Fatal("expected a generated X-Request-ID header")
	}
}

func TestAccessLog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	p := filepath.Join(t.TempDir(), "app.log")
	if err := logger.Init(config.LogConfig{
		Level:  "debug",
		Format: "json",
		Output: "file",
		File:   config.LogFileConfig{Path: p},
	}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer logger.Sync()

	r := gin.New()
	r.Use(middleware.AccessLog())
	r.GET("/hello", func(c *gin.Context) { c.String(200, "hi") })

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/hello?token=secret123", nil))
	logger.Sync()

	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "access") || !strings.Contains(got, "/hello") || !strings.Contains(got, "200") {
		t.Fatalf("access log missing fields: %q", got)
	}
	if strings.Contains(got, "secret123") {
		t.Fatalf("access log leaked query token: %q", got)
	}
}
