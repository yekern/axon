package router

import "net/http"

// Group is a route group sharing a path prefix, middleware, and inherited
// auth/guard metadata. Group middleware runs after global middleware and before
// route-level middleware (core-architecture §4.3).
type Group struct {
	router *Router
	prefix string
	mws    []MiddlewareFunc
	auth   AuthMode
	guard  string
}

// Group creates a nested group under this one. The child inherits the
// parent's auth mode, guard, and middleware as of this call.
func (g *Group) Group(path string, mws ...MiddlewareFunc) *Group {
	return &Group{
		router: g.router,
		prefix: g.prefix + path,
		mws:    append(append([]MiddlewareFunc{}, g.mws...), mws...),
		auth:   g.auth,
		guard:  g.guard,
	}
}

// Auth marks every route subsequently added through this group (and nested
// groups created afterwards) as requiring authentication. Per-route Auth,
// AuthOptional, or Guard calls override the inherited metadata.
func (g *Group) Auth() *Group { g.auth = AuthRequired; return g }

// AuthOptional marks routes subsequently added through this group as
// optional-authenticated. Per-route Auth overrides it.
func (g *Group) AuthOptional() *Group { g.auth = AuthOptional; return g }

// Guard selects the JWT guard inherited by routes subsequently added through
// this group ("" selects the default guard). Per-route Guard overrides it.
func (g *Group) Guard(name string) *Group { g.guard = name; return g }

func (g *Group) route(method, path string, h HandlerFunc) *Route {
	rt := g.router.add(method, g.prefix+path, h, g.mws)
	rt.auth = g.auth
	rt.guard = g.guard
	return rt
}

func (g *Group) GET(path string, h HandlerFunc) *Route {
	return g.route(http.MethodGet, path, h)
}
func (g *Group) POST(path string, h HandlerFunc) *Route {
	return g.route(http.MethodPost, path, h)
}
func (g *Group) PUT(path string, h HandlerFunc) *Route {
	return g.route(http.MethodPut, path, h)
}
func (g *Group) PATCH(path string, h HandlerFunc) *Route {
	return g.route(http.MethodPatch, path, h)
}
func (g *Group) DELETE(path string, h HandlerFunc) *Route {
	return g.route(http.MethodDelete, path, h)
}
func (g *Group) OPTIONS(path string, h HandlerFunc) *Route {
	return g.route(http.MethodOptions, path, h)
}
func (g *Group) HEAD(path string, h HandlerFunc) *Route {
	return g.route(http.MethodHead, path, h)
}
