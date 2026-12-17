package router

import (
	"net/http"
	"strings"
	"testing"
)

func TestResource(t *testing.T) {
	r := newTestRouter(t)
	// Permission/auth metadata chaining requires factories at Build time.
	r.SetAuthFactories(
		func(mode AuthMode, guard string) MiddlewareFunc {
			return func(c *Context) { c.Next() }
		},
		func(perms []string) MiddlewareFunc {
			return func(c *Context) { c.Next() }
		},
	)
	action := func(name string) HandlerFunc {
		return func(c *Context) { c.String(http.StatusOK, name) }
	}
	r.Resource("/photos", ResourceController{
		Index:   action("index"),
		Create:  action("create"),
		Store:   action("store"),
		Show:    func(c *Context) { c.String(http.StatusOK, "show:"+c.Param("id")) },
		Edit:    func(c *Context) { c.String(http.StatusOK, "edit:"+c.Param("id")) },
		Update:  func(c *Context) { c.String(http.StatusOK, "update:"+c.Param("id")) },
		Destroy: func(c *Context) { c.String(http.StatusOK, "destroy:"+c.Param("id")) },
	}).Auth().Perm("photos:manage")

	routes := r.Routes()
	// 7 CRUD actions; update registers both PUT and PATCH (8 method entries).
	if len(routes) != 8 {
		t.Fatalf("resource routes = %d, want 8 method entries (7 actions, update PUT+PATCH)", len(routes))
	}
	names := map[string]int{}
	byMethodPath := map[string]RouteInfo{}
	for _, rt := range routes {
		names[rt.Name]++
		byMethodPath[rt.Method+" "+rt.Path] = rt
		if rt.Auth != AuthRequired {
			t.Errorf("route %s %s auth = %v, want AuthRequired", rt.Method, rt.Path, rt.Auth)
		}
		if len(rt.Permissions) != 1 || rt.Permissions[0] != "photos:manage" {
			t.Errorf("route %s %s perms = %v", rt.Method, rt.Path, rt.Permissions)
		}
	}
	wantNames := []string{
		"photos.index", "photos.create", "photos.store",
		"photos.show", "photos.edit", "photos.update", "photos.destroy",
	}
	for _, name := range wantNames {
		if names[name] == 0 {
			t.Errorf("missing route name %q", name)
		}
	}
	if names["photos.update"] != 1 || names["photos.patch"] != 1 {
		t.Errorf("update/patch names = update:%d patch:%d, want 1/1", names["photos.update"], names["photos.patch"])
	}
	wantRoutes := []string{
		"GET /photos",
		"GET /photos/create",
		"POST /photos",
		"GET /photos/:id",
		"GET /photos/:id/edit",
		"PUT /photos/:id",
		"PATCH /photos/:id",
		"DELETE /photos/:id",
	}
	for _, mp := range wantRoutes {
		if _, ok := byMethodPath[mp]; !ok {
			t.Errorf("missing route %q", mp)
		}
	}

	// Each action dispatches to its handler with the id parameter bound.
	cases := []struct {
		method, path, want string
	}{
		{"GET", "/photos", "index"},
		{"GET", "/photos/create", "create"},
		{"POST", "/photos", "store"},
		{"GET", "/photos/42", "show:42"},
		{"GET", "/photos/42/edit", "edit:42"},
		{"PUT", "/photos/42", "update:42"},
		{"PATCH", "/photos/42", "update:42"},
		{"DELETE", "/photos/42", "destroy:42"},
	}
	for _, tc := range cases {
		w := doRequest(t, r, tc.method, tc.path)
		if w.Code != http.StatusOK || w.Body.String() != tc.want {
			t.Errorf("%s %s = %d %q, want 200 %q", tc.method, tc.path, w.Code, w.Body.String(), tc.want)
		}
	}

	// Unset handlers are not registered; trailing slashes are normalized.
	r2 := newTestRouter(t)
	r2.Resource("/api/users/", ResourceController{
		Index: func(c *Context) { c.String(http.StatusOK, "users") },
	})
	partial := r2.Routes()
	if len(partial) != 1 {
		t.Fatalf("partial resource routes = %d, want 1", len(partial))
	}
	if partial[0].Method != http.MethodGet || partial[0].Path != "/api/users" || partial[0].Name != "users.index" {
		t.Fatalf("partial route = %+v", partial[0])
	}
}

func TestResourcePrefixNameCollision(t *testing.T) {
	r := newTestRouter(t)
	ok := func(c *Context) { c.String(http.StatusOK, c.Request.URL.Path) }
	r.Resource("/api/users", ResourceController{Index: ok})
	r.Resource("/admin/users", ResourceController{Index: ok})
	names := map[string]bool{}
	for _, rt := range r.Routes() {
		names[rt.Name] = true
	}
	for _, want := range []string{"users.index", "admin.users.index"} {
		if !names[want] {
			t.Errorf("missing resource name %q in %v", want, names)
		}
	}
	if w := doRequest(t, r, http.MethodGet, "/api/users"); w.Code != http.StatusOK || w.Body.String() != "/api/users" {
		t.Fatalf("GET /api/users = %d %q", w.Code, w.Body.String())
	}
	if w := doRequest(t, r, http.MethodGet, "/admin/users"); w.Code != http.StatusOK || w.Body.String() != "/admin/users" {
		t.Fatalf("GET /admin/users = %d %q", w.Code, w.Body.String())
	}
}

func TestFallback(t *testing.T) {
	r := newTestRouter(t)
	r.Use(func(c *Context) {
		c.Header("X-MW", "1")
		c.Next()
	})
	r.GET("/ok", func(c *Context) { c.String(http.StatusOK, "ok") })
	r.Fallback(func(c *Context) {
		c.String(http.StatusNotFound, "custom 404: "+c.Request.Method)
	})

	// Matched route unaffected.
	w := doRequest(t, r, "GET", "/ok")
	if w.Code != http.StatusOK || w.Body.String() != "ok" || w.Header().Get("X-MW") != "1" {
		t.Fatalf("GET /ok = %d %q mw=%q", w.Code, w.Body.String(), w.Header().Get("X-MW"))
	}

	// Unmatched GET runs the fallback through the global middleware chain.
	w = doRequest(t, r, "GET", "/missing")
	if w.Code != http.StatusNotFound || w.Body.String() != "custom 404: GET" {
		t.Fatalf("GET /missing = %d %q", w.Code, w.Body.String())
	}
	if w.Header().Get("X-MW") != "1" {
		t.Fatalf("fallback did not run global middleware: %q", w.Header().Get("X-MW"))
	}

	// Unmatched HEAD also reaches fallback.
	w = doRequest(t, r, "HEAD", "/missing")
	if w.Code != http.StatusNotFound || w.Body.String() != "custom 404: HEAD" {
		t.Fatalf("HEAD /missing = %d %q", w.Code, w.Body.String())
	}

	// Other unmatched methods keep the default 404 and skip the fallback handler.
	req, err := http.NewRequest(http.MethodPost, "/missing", nil)
	if err != nil {
		t.Fatal(err)
	}
	w = doRequest(t, r, req.Method, req.URL.Path)
	if w.Code != http.StatusNotFound {
		t.Fatalf("POST /missing = %d, want 404", w.Code)
	}
	if strings.Contains(w.Body.String(), "custom 404") {
		t.Fatalf("POST /missing ran fallback handler: %q", w.Body.String())
	}
}
