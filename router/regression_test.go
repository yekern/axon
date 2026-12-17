package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMaxBodyGuardRunsBeforeGlobalMiddleware(t *testing.T) {
	r := newTestRouter(t)
	r.SetMaxBodyBytes(4)
	var read atomic.Int64
	r.Use(func(c *Context) {
		if c.Request.Body != nil {
			b, _ := io.ReadAll(c.Request.Body)
			read.Store(int64(len(b)))
		}
		c.Next()
	})
	r.POST("/x", func(c *Context) { c.Success(nil) })

	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader("0123456789"))
	req.ContentLength = 10
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", w.Code)
	}
	if read.Load() != 0 {
		t.Fatalf("global middleware read %d bytes before body guard", read.Load())
	}
}

func TestToAbsoluteHonorsRequestURLScheme(t *testing.T) {
	r := newTestRouter(t)
	r.GET("/users/:id", func(c *Context) {
		u, err := c.URL().ToAbsolute("user.show", map[string]string{"id": "42"})
		if err != nil {
			c.Fail(nil)
			return
		}
		c.String(http.StatusOK, u)
	}).Name("user.show")

	req := httptest.NewRequest(http.MethodGet, "http://example.com/users/1", nil)
	req.TLS = nil
	req.URL.Scheme = "https"
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.String() != "https://example.com/users/42" {
		t.Fatalf("ToAbsolute = %d %q", w.Code, w.Body.String())
	}
}
