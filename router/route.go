package router

import (
	"net/http"
	"strings"
)

// HandlerFunc is a request handler operating on the wrapped Context.
type HandlerFunc func(*Context)

// MiddlewareFunc is a middleware operating on the wrapped Context; call
// c.Next() to continue the chain (gin mental model).
type MiddlewareFunc func(*Context)

// AuthMode controls whether a route requires authentication.
type AuthMode int

const (
	AuthNone     AuthMode = iota // anonymous
	AuthOptional                 // authenticated if a token is present, else anonymous
	AuthRequired                 // must be authenticated
)

// Route is a fluent route builder. Register with GET/POST/… then chain
// .Auth().Perm().Name().Middleware().NoCSRF() to set metadata before the route
// is materialized into gin at Build time. Fields are unexported because their
// fluent setters share their names (Go disallows a field and method with the
// same name); read the metadata via Routes()' RouteInfo.
type Route struct {
	method      string
	path        string
	name        string
	handler     HandlerFunc
	auth        AuthMode
	guard       string // auth guard name ("" → default)
	permissions []string
	noCSRF      bool
	raw         bool             // bypass mountContext and the global middleware chain
	middleware  []MiddlewareFunc // route-level (group middleware is prepended)
}

// RouteInfo is the introspection view of a Route, returned by Routes() for
// routes:list and permission auditing.
type RouteInfo struct {
	Method      string
	Path        string
	Name        string
	Auth        AuthMode
	Guard       string
	Permissions []string
	NoCSRF      bool
}

// Auth marks the route as requiring authentication.
func (r *Route) Auth() *Route { r.auth = AuthRequired; return r }

// AuthOptional marks the route as optional-authenticated.
func (r *Route) AuthOptional() *Route { r.auth = AuthOptional; return r }

// Guard selects which JWT guard authenticates this route ("" → default guard).
func (r *Route) Guard(name string) *Route { r.guard = name; return r }

// Perm appends required permission codes.
func (r *Route) Perm(perms ...string) *Route {
	r.permissions = append(r.permissions, perms...)
	return r
}

// Name sets the route's logical name.
func (r *Route) Name(name string) *Route { r.name = name; return r }

// Middleware appends route-level middleware.
func (r *Route) Middleware(mws ...MiddlewareFunc) *Route {
	r.middleware = append(r.middleware, mws...)
	return r
}

// NoCSRF opts the route out of CSRF protection.
func (r *Route) NoCSRF() *Route { r.noCSRF = true; return r }

// Raw marks the route as raw: it bypasses mountContext and the entire global
// middleware chain (session/CSRF/rate limiting/access log). Intended for
// liveness/readiness probes.
func (r *Route) Raw() *Route { r.raw = true; return r }

// info snapshots the route metadata for introspection.
func (r *Route) info() RouteInfo {
	return RouteInfo{
		Method:      r.method,
		Path:        r.path,
		Name:        r.name,
		Auth:        r.auth,
		Guard:       r.guard,
		Permissions: append([]string{}, r.permissions...),
		NoCSRF:      r.noCSRF,
	}
}

// ResourceController declares the seven RESTful CRUD handlers for
// Router.Resource. Nil handlers are not registered.
type ResourceController struct {
	Index   HandlerFunc // GET    <path>
	Create  HandlerFunc // GET    <path>/create
	Store   HandlerFunc // POST   <path>
	Show    HandlerFunc // GET    <path>/:id
	Edit    HandlerFunc // GET    <path>/:id/edit
	Update  HandlerFunc // PUT/PATCH <path>/:id
	Destroy HandlerFunc // DELETE <path>/:id
}

// ResourceRoute is the chainable result of Router.Resource; metadata methods
// apply to every route registered for the resource.
type ResourceRoute struct {
	routes []*Route
}

// Auth marks every resource route as requiring authentication.
func (rr *ResourceRoute) Auth() *ResourceRoute {
	for _, rt := range rr.routes {
		rt.Auth()
	}
	return rr
}

// AuthOptional marks every resource route as optional-authenticated.
func (rr *ResourceRoute) AuthOptional() *ResourceRoute {
	for _, rt := range rr.routes {
		rt.AuthOptional()
	}
	return rr
}

// Guard selects the JWT guard for every resource route.
func (rr *ResourceRoute) Guard(name string) *ResourceRoute {
	for _, rt := range rr.routes {
		rt.Guard(name)
	}
	return rr
}

// Perm appends required permission codes to every resource route.
func (rr *ResourceRoute) Perm(perms ...string) *ResourceRoute {
	for _, rt := range rr.routes {
		rt.Perm(perms...)
	}
	return rr
}

// Middleware appends route-level middleware to every resource route.
func (rr *ResourceRoute) Middleware(mws ...MiddlewareFunc) *ResourceRoute {
	for _, rt := range rr.routes {
		rt.Middleware(mws...)
	}
	return rr
}

// NoCSRF opts every resource route out of CSRF protection.
func (rr *ResourceRoute) NoCSRF() *ResourceRoute {
	for _, rt := range rr.routes {
		rt.NoCSRF()
	}
	return rr
}

// Resource registers the standard RESTful CRUD routes whose handlers are set
// in c. Paths use the router's :id parameter and names follow
// <resource>.<action> (for /photos: photos.index, photos.create, photos.store,
// photos.show, photos.edit, photos.update, photos.destroy). Update registers
// both PUT and PATCH. The returned ResourceRoute applies fluent metadata
// (Auth/Perm/Middleware/NoCSRF) to every registered route.
func (r *Router) Resource(path string, c ResourceController) *ResourceRoute {
	base := resourceBase(path)
	name := resourceName(base)
	rr := &ResourceRoute{}
	add := func(method, p, action string, h HandlerFunc) {
		if h == nil {
			return
		}
		rt := r.add(method, p, h, nil).Name(name + "." + action)
		rr.routes = append(rr.routes, rt)
	}
	add(http.MethodGet, joinResourcePath(base, ""), "index", c.Index)
	add(http.MethodGet, joinResourcePath(base, "create"), "create", c.Create)
	add(http.MethodPost, joinResourcePath(base, ""), "store", c.Store)
	add(http.MethodGet, joinResourcePath(base, ":id"), "show", c.Show)
	add(http.MethodGet, joinResourcePath(base, ":id/edit"), "edit", c.Edit)
	add(http.MethodPut, joinResourcePath(base, ":id"), "update", c.Update)
	add(http.MethodPatch, joinResourcePath(base, ":id"), "update", c.Update)
	add(http.MethodDelete, joinResourcePath(base, ":id"), "destroy", c.Destroy)
	return rr
}

// Fallback registers a handler for unmatched GET/HEAD routes (typically a
// custom 404 page). Other methods keep the default 404. Call before Build.
func (r *Router) Fallback(h HandlerFunc) {
	r.fallback = h
}

func resourceBase(path string) string {
	return "/" + strings.Trim(path, "/")
}

func resourceName(base string) string {
	if base == "/" {
		return "root"
	}
	return base[strings.LastIndexByte(base, '/')+1:]
}

func joinResourcePath(base, suffix string) string {
	if suffix == "" {
		return base
	}
	if base == "/" {
		return "/" + suffix
	}
	return base + "/" + suffix
}
