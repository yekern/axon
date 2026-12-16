package router

import "net/http"

// Group is a route group sharing a path prefix and middleware. Group
// middleware runs after global middleware and before route-level middleware
// (core-architecture §4.3).
type Group struct {
	router *Router
	prefix string
	mws    []MiddlewareFunc
}

// Group creates a nested group under this one.
func (g *Group) Group(path string, mws ...MiddlewareFunc) *Group {
	return &Group{
		router: g.router,
		prefix: g.prefix + path,
		mws:    append(append([]MiddlewareFunc{}, g.mws...), mws...),
	}
}

func (g *Group) GET(path string, h HandlerFunc) *Route {
	return g.router.add(http.MethodGet, g.prefix+path, h, g.mws)
}
func (g *Group) POST(path string, h HandlerFunc) *Route {
	return g.router.add(http.MethodPost, g.prefix+path, h, g.mws)
}
func (g *Group) PUT(path string, h HandlerFunc) *Route {
	return g.router.add(http.MethodPut, g.prefix+path, h, g.mws)
}
func (g *Group) PATCH(path string, h HandlerFunc) *Route {
	return g.router.add(http.MethodPatch, g.prefix+path, h, g.mws)
}
func (g *Group) DELETE(path string, h HandlerFunc) *Route {
	return g.router.add(http.MethodDelete, g.prefix+path, h, g.mws)
}
func (g *Group) OPTIONS(path string, h HandlerFunc) *Route {
	return g.router.add(http.MethodOptions, g.prefix+path, h, g.mws)
}
func (g *Group) HEAD(path string, h HandlerFunc) *Route {
	return g.router.add(http.MethodHead, g.prefix+path, h, g.mws)
}
