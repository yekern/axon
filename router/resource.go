package router

import (
	"fmt"
	"net/http"
	"strings"
)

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
