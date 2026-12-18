package router

import (
	"net/http"
	"reflect"
	"testing"
)

func TestGroupAuthGuardInheritance(t *testing.T) {
	r := newTestRouter(t)
	type authCall struct {
		mode  AuthMode
		guard string
	}
	var calls []authCall
	r.SetAuthFactories(func(mode AuthMode, guard string) MiddlewareFunc {
		return func(c *Context) {
			calls = append(calls, authCall{mode: mode, guard: guard})
			c.Next()
		}
	}, nil)

	noop := func(c *Context) { c.Status(http.StatusNoContent) }
	r.GET("/public", noop)

	// Protected group: routes added afterwards inherit AuthRequired + admin.
	admin := r.Group("/admin").Auth().Guard("admin")
	admin.GET("/users", noop).Name("admin.users")
	admin.POST("/sync", noop)

	// Nested groups inherit metadata, and can override auth/guard.
	v1 := admin.Group("/v1")
	v1.GET("/stats", noop)
	feed := admin.Group("/feed").AuthOptional().Guard("user")
	feed.GET("/timeline", noop)
	feed.GET("/private", noop).Auth()

	// Per-route overrides take precedence over group metadata.
	admin.GET("/optional", noop).AuthOptional()
	admin.GET("/default-guard", noop).Guard("default")
	// Routes added outside the group remain anonymous.
	r.GET("/later", noop)

	want := map[string]struct {
		mode  AuthMode
		guard string
	}{
		"GET /public":              {AuthNone, ""},
		"GET /admin/users":         {AuthRequired, "admin"},
		"POST /admin/sync":         {AuthRequired, "admin"},
		"GET /admin/v1/stats":      {AuthRequired, "admin"},
		"GET /admin/feed/timeline": {AuthOptional, "user"},
		"GET /admin/feed/private":  {AuthRequired, "user"},
		"GET /admin/optional":      {AuthOptional, "admin"},
		"GET /admin/default-guard": {AuthRequired, "default"},
		"GET /later":               {AuthNone, ""},
	}
	got := r.Routes()
	if len(got) != len(want) {
		t.Fatalf("routes = %d, want %d", len(got), len(want))
	}
	for _, rt := range got {
		key := rt.Method + " " + rt.Path
		w, ok := want[key]
		if !ok {
			t.Errorf("unexpected route %s", key)
			continue
		}
		if rt.Auth != w.mode || rt.Guard != w.guard {
			t.Errorf("%s auth/guard = %v/%q, want %v/%q", key, rt.Auth, rt.Guard, w.mode, w.guard)
		}
	}

	if err := r.Build(); err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, tc := range []struct {
		method, path string
		want         []authCall
	}{
		{"GET", "/public", nil},
		{"GET", "/admin/users", []authCall{{AuthRequired, "admin"}}},
		{"POST", "/admin/sync", []authCall{{AuthRequired, "admin"}}},
		{"GET", "/admin/v1/stats", []authCall{{AuthRequired, "admin"}}},
		{"GET", "/admin/feed/timeline", []authCall{{AuthOptional, "user"}}},
		{"GET", "/admin/feed/private", []authCall{{AuthRequired, "user"}}},
		{"GET", "/admin/optional", []authCall{{AuthOptional, "admin"}}},
		{"GET", "/admin/default-guard", []authCall{{AuthRequired, "default"}}},
		{"GET", "/later", nil},
	} {
		calls = nil
		w := doRequest(t, r, tc.method, tc.path)
		if w.Code != http.StatusNoContent {
			t.Fatalf("%s %s status = %d, want %d", tc.method, tc.path, w.Code, http.StatusNoContent)
		}
		if !reflect.DeepEqual(calls, tc.want) {
			t.Fatalf("%s %s auth calls = %+v, want %+v", tc.method, tc.path, calls, tc.want)
		}
	}
}
