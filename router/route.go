package router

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
	guard       string   // auth guard name ("" → default)
	permissions []string
	noCSRF      bool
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
