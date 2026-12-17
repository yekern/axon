package router

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/support"
)

func newTestRouter(t *testing.T) *Router {
	t.Helper()
	gin.SetMode(gin.TestMode)
	return NewRouter("")
}

func doRequest(t *testing.T, r *Router, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	return doRequestBody(t, r, method, path, "", "")
}

func doRequestBody(t *testing.T, r *Router, method, path, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, req)
	return w
}

func TestBuildChain(t *testing.T) {
	r := newTestRouter(t)
	var order []string
	record := func(tag string) MiddlewareFunc {
		return func(c *Context) {
			order = append(order, tag)
			c.Next()
		}
	}
	r.Use(record("global"))
	r.SetAuthFactories(
		func(mode AuthMode, guard string) MiddlewareFunc {
			return func(c *Context) { order = append(order, "auth"); c.Next() }
		},
		func(perms []string) MiddlewareFunc {
			return func(c *Context) { order = append(order, "perm"); c.Next() }
		},
	)
	r.GET("/x", func(c *Context) {
		order = append(order, "handler")
		c.Status(http.StatusNoContent)
	}).Auth().Perm("x:read").Middleware(record("route"))

	doRequest(t, r, "GET", "/x")

	want := []string{"global", "route", "auth", "perm", "handler"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("chain order = %v, want %v", order, want)
	}
}

func TestContextShare(t *testing.T) {
	r := newTestRouter(t)
	var current *Context
	var handlerSame bool
	var leakedScope bool
	r.Use(func(c *Context) {
		current = c
		if c.HasScope("leak") {
			leakedScope = true
		}
		c.AddScope("leak")
		c.Next()
	})
	r.GET("/x", func(c *Context) {
		handlerSame = c == current
		c.Status(http.StatusNoContent)
	})

	// Within a request, middleware and handler share the same *Context.
	// Across requests sync.Pool may discard entries at any GC, so reuse is not
	// guaranteed; what matters is that pooled state (scopes) is reset.
	doRequest(t, r, "GET", "/x")
	if !handlerSame {
		t.Fatal("handler context differs from middleware context")
	}
	doRequest(t, r, "GET", "/x")
	if leakedScope {
		t.Fatal("context scopes leaked across requests")
	}
}

func TestRoutes(t *testing.T) {
	r := newTestRouter(t)
	r.GET("/a", func(c *Context) {}).Name("a.list").Auth()
	r.POST("/b", func(c *Context) {}).Perm("b:create", "b:write").NoCSRF()

	routes := r.Routes()
	if len(routes) != 2 {
		t.Fatalf("len = %d, want 2", len(routes))
	}

	a := routes[0]
	if a.Method != http.MethodGet || a.Path != "/a" || a.Name != "a.list" || a.Auth != AuthRequired {
		t.Fatalf("route a = %+v", a)
	}
	if a.NoCSRF || len(a.Permissions) != 0 {
		t.Fatalf("route a flags = %+v", a)
	}

	b := routes[1]
	if b.Method != http.MethodPost || b.Path != "/b" || b.Auth != AuthNone || !b.NoCSRF {
		t.Fatalf("route b = %+v", b)
	}
	if !reflect.DeepEqual(b.Permissions, []string{"b:create", "b:write"}) {
		t.Fatalf("route b perms = %v", b.Permissions)
	}
}

func TestFluentAPI(t *testing.T) {
	r := newTestRouter(t)
	r.SetAuthFactories(
		func(mode AuthMode, guard string) MiddlewareFunc { return func(c *Context) { c.Next() } },
		func(perms []string) MiddlewareFunc { return func(c *Context) { c.Next() } },
	)
	r.GET("/users/:id", func(c *Context) {
		c.String(http.StatusOK, "uid="+c.Param("id"))
	}).Auth().Perm("user:read").Name("user.show").NoCSRF().Middleware(func(c *Context) {
		c.Header("X-MW", "yes")
		c.Next()
	})

	routes := r.Routes()
	if len(routes) != 1 {
		t.Fatalf("len = %d", len(routes))
	}
	rt := routes[0]
	if rt.Name != "user.show" || rt.Auth != AuthRequired || !rt.NoCSRF {
		t.Fatalf("fluent metadata = %+v", rt)
	}
	if !reflect.DeepEqual(rt.Permissions, []string{"user:read"}) {
		t.Fatalf("perms = %v", rt.Permissions)
	}

	w := doRequest(t, r, "GET", "/users/42")
	if w.Body.String() != "uid=42" {
		t.Fatalf("body = %q", w.Body.String())
	}
	if w.Header().Get("X-MW") != "yes" {
		t.Fatal("route middleware not applied")
	}
}

func TestURL(t *testing.T) {
	r := NewRouter("https://example.com")
	r.GET("/users/:id", func(c *Context) {
		u := c.URL()
		to, err := u.To("user.show", map[string]string{"id": "42"})
		if err != nil {
			c.String(http.StatusInternalServerError, "to err: "+err.Error())
			return
		}
		abs, err := u.ToAbsolute("user.show", map[string]string{"id": "42"})
		if err != nil {
			c.String(http.StatusInternalServerError, "abs err: "+err.Error())
			return
		}
		c.String(http.StatusOK, to+"|"+abs)
	}).Name("user.show")

	w := doRequest(t, r, "GET", "/users/1")
	if w.Body.String() != "/users/42|https://example.com/users/42" {
		t.Fatalf("got %q", w.Body.String())
	}

	// unknown route
	if _, err := (&URLGenerator{router: r}).To("nope", nil); err == nil {
		t.Fatal("expected error for unknown route")
	}
	// missing param
	if _, err := fillParams("/users/:id", map[string]string{}); err == nil {
		t.Fatal("expected error for missing param")
	}
	// catch-all param
	got, err := fillParams("/files/*path", map[string]string{"path": "a/b.txt"})
	if err != nil || got != "/files/a/b.txt" {
		t.Fatalf("catch-all = %q, %v", got, err)
	}
}

func TestQueryInt(t *testing.T) {
	r := newTestRouter(t)
	r.GET("/q/:id", func(c *Context) {
		a, _ := c.QueryInt("a")
		def := c.QueryIntDefault("missing", 7)
		d, _ := c.QueryInt64("d")
		id, _ := c.ParamInt64("id")
		bo, _ := c.QueryBool("bool")
		c.String(http.StatusOK, fmt.Sprintf("%d|%d|%d|%d|%t", a, def, d, id, bo))
	})

	w := doRequest(t, r, "GET", "/q/99?a=42&d=12345678901&bool=true")
	if w.Body.String() != "42|7|12345678901|99|true" {
		t.Fatalf("got %q", w.Body.String())
	}
}

func TestInput(t *testing.T) {
	r := newTestRouter(t)
	r.POST("/p/:key", func(c *Context) {
		c.String(http.StatusOK, c.Input("key"))
	})

	// query hit
	if w := doRequest(t, r, "POST", "/p/pathval?key=queryval"); w.Body.String() != "queryval" {
		t.Fatalf("query = %q", w.Body.String())
	}
	// body hit (form)
	if w := doRequestBody(t, r, "POST", "/p/pathval", "application/x-www-form-urlencoded", "key=bodyval"); w.Body.String() != "bodyval" {
		t.Fatalf("body = %q", w.Body.String())
	}
	// path hit (fallback)
	if w := doRequest(t, r, "POST", "/p/pathval"); w.Body.String() != "pathval" {
		t.Fatalf("path = %q", w.Body.String())
	}
}

func TestScope(t *testing.T) {
	r := newTestRouter(t)
	r.GET("/s", func(c *Context) {
		c.AddScope("a:read")
		c.AddScope("a:read") // dedupe
		c.String(http.StatusOK, fmt.Sprintf("%t|%t", c.HasScope("a:read"), c.HasScope("b:read")))
	})

	w := doRequest(t, r, "GET", "/s")
	if w.Body.String() != "true|false" {
		t.Fatalf("got %q", w.Body.String())
	}
}

func TestBuildMissingFactoryReturnsError(t *testing.T) {
	r := newTestRouter(t)
	r.GET("/x", func(c *Context) {}).Auth()
	if err := r.Build(); err == nil || !strings.Contains(err.Error(), "auth factory") {
		t.Fatalf("Build error = %v, want missing auth factory", err)
	}
	// Handler must return a safe 500 instead of panicking when Build failed.
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("Handler after failed Build = %d, want 500", w.Code)
	}
}

func TestBuildParamNameCollision(t *testing.T) {
	r := newTestRouter(t)
	r.GET("/users/:id", func(c *Context) { c.String(http.StatusOK, "get") })
	r.POST("/users/:name", func(c *Context) { c.String(http.StatusOK, "post") })

	// Build must not panic: distinct param names across methods normalize to one
	// OPTIONS entry (gin keeps a separate tree per method).
	w := doRequest(t, r, "OPTIONS", "/users/123")
	if w.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", w.Code)
	}
	if w := doRequest(t, r, "GET", "/users/123"); w.Code != http.StatusOK {
		t.Fatalf("GET status = %d", w.Code)
	}
	if w := doRequest(t, r, "POST", "/users/123"); w.Code != http.StatusOK {
		t.Fatalf("POST status = %d", w.Code)
	}
}

func TestIdentity(t *testing.T) {
	r := newTestRouter(t)
	r.Use(func(c *Context) {
		// simulate what the auth middleware does: inject the principal into KV
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		c.Next()
	})
	r.GET("/me", func(c *Context) {
		if id := c.Identity(); id != nil {
			c.String(http.StatusOK, "authed:"+id.UserID)
			return
		}
		c.String(http.StatusOK, "anon")
	})

	if w := doRequest(t, r, "GET", "/me"); w.Body.String() != "authed:u1" {
		t.Fatalf("got %q", w.Body.String())
	}
}

func TestNoRouteRunsGlobalMiddleware(t *testing.T) {
	r := newTestRouter(t)
	r.Use(func(c *Context) {
		c.Header("X-MW", "1")
		c.Next()
	})
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		w := doRequest(t, r, method, "/missing")
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s /missing = %d, want 404", method, w.Code)
		}
		if w.Header().Get("X-MW") != "1" {
			t.Fatalf("%s /missing did not run global middleware", method)
		}
	}
}

func TestRawRouteBypassesGlobalMiddleware(t *testing.T) {
	r := newTestRouter(t)
	r.Use(func(c *Context) {
		c.Header("X-MW", "1")
		c.Next()
	})
	r.GET("/probe", func(c *Context) { c.Status(http.StatusOK) }).Raw()
	w := doRequest(t, r, "GET", "/probe")
	if w.Code != http.StatusOK || w.Header().Get("X-MW") != "" {
		t.Fatalf("raw probe = %d mw=%q", w.Code, w.Header().Get("X-MW"))
	}
}
