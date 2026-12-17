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
