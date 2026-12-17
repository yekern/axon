package router

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

func TestBuildRejectsRawWithSecurityMetadata(t *testing.T) {
	mw := func(c *Context) { c.Next() }
	cases := []struct {
		name  string
		build func(*Router)
	}{
		{
			name: "auth",
			build: func(r *Router) {
				r.GET("/raw", func(c *Context) { c.Status(200) }).Auth().Raw()
			},
		},
		{
			name: "guard",
			build: func(r *Router) {
				r.GET("/raw", func(c *Context) { c.Status(200) }).Guard("admin").Raw()
			},
		},
		{
			name: "perm",
			build: func(r *Router) {
				r.GET("/raw", func(c *Context) { c.Status(200) }).Perm("admin:read").Raw()
			},
		},
		{
			name: "middleware",
			build: func(r *Router) {
				r.GET("/raw", func(c *Context) { c.Status(200) }).Middleware(mw).Raw()
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRouter(t)
			r.SetAuthFactories(
				func(AuthMode, string) MiddlewareFunc { return func(c *Context) { c.Next() } },
				func([]string) MiddlewareFunc { return func(c *Context) { c.Next() } },
			)
			tc.build(r)
			if err := r.Build(); err == nil || !strings.Contains(err.Error(), "raw route") {
				t.Fatalf("Build error = %v, want raw route contract error", err)
			}
		})
	}
}

func TestBuildConvertsGinConflictToError(t *testing.T) {
	r := newTestRouter(t)
	r.GET("/users/:id", func(c *Context) { c.Status(200) })
	r.GET("/users/:name", func(c *Context) { c.Status(200) })
	if err := r.Build(); err == nil {
		t.Fatal("expected Build error for conflicting route parameters")
	}
	// Build failure is cached and Handler responds 500 without panicking.
	if err2 := r.Build(); err2 == nil {
		t.Fatal("second Build should return cached error")
	}
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/users/1", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("Handler after conflict = %d, want 500", w.Code)
	}
}

func TestHandlerDrainRejectsNewRequestsAndWaitsActive(t *testing.T) {
	r := newTestRouter(t)
	started := make(chan struct{})
	release := make(chan struct{})
	r.GET("/x", func(c *Context) {
		close(started)
		<-release
		c.String(http.StatusOK, "ok")
	})
	h := r.Handler()
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
		done <- w.Code
	}()
	<-started
	if got := r.ActiveRequests(); got != 1 {
		t.Fatalf("ActiveRequests = %d, want 1", got)
	}
	r.BeginDrain()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("request during drain = %d, want 503", w.Code)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	waitErr := make(chan error, 1)
	go func() { waitErr <- r.WaitActive(waitCtx) }()
	select {
	case err := <-waitErr:
		t.Fatalf("WaitActive returned early while handler running: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if code := <-done; code != http.StatusOK {
		t.Fatalf("in-flight request status = %d, want 200", code)
	}
	if err := <-waitErr; err != nil {
		t.Fatalf("WaitActive: %v", err)
	}
	if got := r.ActiveRequests(); got != 0 {
		t.Fatalf("ActiveRequests after drain = %d, want 0", got)
	}
}

func TestHandlerCallBeforeRoutesDoesNotFreezeBuild(t *testing.T) {
	r := newTestRouter(t)
	h := r.Handler() // must not materialize routes yet
	r.GET("/late", func(c *Context) { c.String(http.StatusOK, "late") })
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/late", nil))
	if w.Code != http.StatusOK || w.Body.String() != "late" {
		t.Fatalf("early Handler did not see late route: %d %q", w.Code, w.Body.String())
	}
}
