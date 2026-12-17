package router

import (
	"fmt"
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
	upgrade     bool             // WebSocket upgrade route (not representable as normal JSON op)
	middleware  []MiddlewareFunc // route-level (group middleware is prepended)
	docs        RouteDocs
}

// RouteResponseDoc describes one documented response for API docs generation.
// Body is an optional zero value of the response data DTO (the envelope is
// added automatically by apidoc); nil means an envelope-only/error response.
type RouteResponseDoc struct {
	Status      int
	Description string
	Body        any
}

// RouteDocs holds optional API documentation metadata for a route. The router
// itself does not depend on an OpenAPI implementation; apidoc consumes it.
type RouteDocs struct {
	Summary     string
	Description string
	Tags        []string
	Deprecated  bool
	Hidden      bool
	Query       any // zero value of a struct describing query parameters
	Request     any // zero value of a struct describing the JSON body
	Responses   []RouteResponseDoc
}

// RouteInfo is the introspection view of a Route, returned by Routes() for
// routes:list, permission auditing, and API documentation generation.
type RouteInfo struct {
	Method      string
	Path        string
	Name        string
	Auth        AuthMode
	Guard       string
	Permissions []string
	NoCSRF      bool
	Raw         bool
	Upgrade     bool
	Docs        RouteDocs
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

// Summary sets the short API documentation summary.
func (r *Route) Summary(s string) *Route { r.docs.Summary = s; return r }

// Description sets the API documentation description.
func (r *Route) Description(s string) *Route { r.docs.Description = s; return r }

// Tags appends OpenAPI tag names assigned to the route.
func (r *Route) Tags(tags ...string) *Route {
	r.docs.Tags = append(r.docs.Tags, tags...)
	return r
}

// Deprecated marks the route deprecated in API documentation.
func (r *Route) Deprecated() *Route { r.docs.Deprecated = true; return r }

// Hidden excludes the route from generated API documentation.
func (r *Route) Hidden() *Route { r.docs.Hidden = true; return r }

// Query sets a zero value of a struct describing query parameters. Fields use
// `query` (or `form`/`json`) and `validate` tags.
func (r *Route) Query(model any) *Route { r.docs.Query = model; return r }

// Request sets a zero value of a struct describing the JSON request body.
func (r *Route) Request(model any) *Route { r.docs.Request = model; return r }

// Response appends one documented response. status is the HTTP status code;
// body is an optional zero value of the response data DTO (the unified
// envelope is generated automatically).
func (r *Route) Response(status int, description string, body any) *Route {
	r.docs.Responses = append(r.docs.Responses, RouteResponseDoc{
		Status: status, Description: description, Body: body,
	})
	return r
}

// Doc replaces the route's documentation metadata in bulk.
func (r *Route) Doc(docs RouteDocs) *Route {
	r.docs = cloneRouteDocs(docs)
	return r
}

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
		Raw:         r.raw,
		Upgrade:     r.upgrade,
		Docs:        cloneRouteDocs(r.docs),
	}
}

func cloneRouteDocs(d RouteDocs) RouteDocs {
	out := d
	out.Tags = append([]string(nil), d.Tags...)
	out.Responses = append([]RouteResponseDoc(nil), d.Responses...)
	return out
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
// photos.show, photos.edit, photos.update, photos.patch, photos.destroy).
// PUT is named update and PATCH is named patch so every route has a unique
// logical name. When two resources share the same final path segment (for
// example /api/users and /admin/users), the later resource uses a
// path-qualified name (api.users.index/admin.users.index) to avoid collisions.
// The returned ResourceRoute applies fluent metadata (Auth/Perm/Middleware/
// NoCSRF) to every registered route.
func (r *Router) Resource(path string, c ResourceController) *ResourceRoute {
	base := resourceBase(path)
	name := r.resourceName(base)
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
	add(http.MethodPatch, joinResourcePath(base, ":id"), "patch", c.Update)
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

// resourceName returns the route-name prefix for a new Resource route. The
// simple final path segment is kept for backward compatibility unless another
// route already owns that prefix; in that case the full path qualified name is
// used (and a numeric suffix if even that is taken).
func (r *Router) resourceName(base string) string {
	name := resourceName(base)
	if !r.routeNamePrefixUsed(name) {
		return name
	}
	qualified := resourceQualifiedName(base)
	if qualified != name && !r.routeNamePrefixUsed(qualified) {
		return qualified
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s_%d", qualified, i)
		if !r.routeNamePrefixUsed(candidate) {
			return candidate
		}
	}
}

func (r *Router) routeNamePrefixUsed(prefix string) bool {
	dot := prefix + "."
	for _, rt := range r.routes {
		if rt.name == prefix || strings.HasPrefix(rt.name, dot) {
			return true
		}
	}
	return false
}

func resourceQualifiedName(base string) string {
	trimmed := strings.Trim(base, "/")
	if trimmed == "" {
		return "root"
	}
	parts := strings.Split(trimmed, "/")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || part == ":id" || part == "*" {
			part = "route"
		}
		parts[i] = part
	}
	return strings.Join(parts, ".")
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
