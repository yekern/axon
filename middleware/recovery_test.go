package middleware_test

import (
	"encoding/json"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
)

func TestRecovery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := router.NewRouter("")
	r.Use(middleware.Recovery())
	r.GET("/panic", func(c *router.Context) {
		panic("secret-boom-value")
	})

	req := httptest.NewRequest("GET", "/panic", nil)
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, req)

	if w.Code != nethttp.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	body := w.Body.String()

	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("body %q: %v", body, err)
	}
	if m["code"] != float64(10000) {
		t.Fatalf("code = %v, want 10000", m["code"])
	}
	if m["message"] != "internal server error" {
		t.Fatalf("message = %v", m["message"])
	}
	// no stack or panic detail leaked
	if strings.Contains(body, "secret-boom-value") || strings.Contains(body, "goroutine") || strings.Contains(body, "stack") {
		t.Fatalf("response leaked panic details: %q", body)
	}
}

func TestRecoveryNoPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := router.NewRouter("")
	r.Use(middleware.Recovery())
	r.GET("/ok", func(c *router.Context) {
		c.Success("fine")
	})

	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/ok", nil))
	if w.Code != nethttp.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
}
