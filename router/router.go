package router

import (
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/websocket"
)

// contextInstanceKey stores the *Context in the gin KV store so the wrap
// adapters can recover it across the gin.HandlerFunc boundary.
const contextInstanceKey = "axon:context"

// Router wraps a gin.Engine with typed Context handling, route metadata and
// fluent auth/permission chaining. Routes are recorded and materialized into
// the engine at Build time, so the fluent chain (GET(...).Auth().Perm(...))
// can mutate a route before it is built.
type Router struct {
	engine  *gin.Engine
	baseURL string // app.url

	global []MiddlewareFunc
	routes []*Route

	authFactory func(AuthMode, string) MiddlewareFunc
	permFactory func([]string) MiddlewareFunc

	services func(*Context) // per-request service injector (bootstrap)

	ws    *websocket.Manager // websocket hub (set via SetWebSocket)
	pool  sync.Pool
	built bool
}

// NewRouter creates a Router over a bare gin engine (no default middleware;
// bootstrap assembles the fixed order, middleware.md §1).
func NewRouter(baseURL string) *Router {
	r := &Router{
		engine:  gin.New(),
		baseURL: baseURL,
	}
	r.pool.New = func() any { return &Context{} }
	return r
}

// Use registers global middleware (runs after mountContext, before group and
// route middleware).
func (r *Router) Use(mws ...MiddlewareFunc) {
	r.global = append(r.global, mws...)
}

// Group returns a route group under path with the given middleware.
func (r *Router) Group(path string, mws ...MiddlewareFunc) *Group {
	return &Group{router: r, prefix: path, mws: mws}
}

// SetAuthFactories injects the auth/permission middleware factories. The auth
// factory receives the route's guard name ("" → default) so bootstrap can wire
// middleware.AuthRequired per guard; router never imports middleware.
func (r *Router) SetAuthFactories(auth func(AuthMode, string) MiddlewareFunc, perm func([]string) MiddlewareFunc) {
	r.authFactory = auth
	r.permFactory = perm
}

// SetServices injects the per-request service injector (bootstrap provides it;
// it stores app.DB()/app.Cache()/… into the request KV).
func (r *Router) SetServices(fn func(*Context)) {
	r.services = fn
}

// SetWebSocket wires the websocket hub for Upgrade routes.
func (r *Router) SetWebSocket(m *websocket.Manager) {
	r.ws = m
}

// Routes returns the registered route metadata, in registration order.
func (r *Router) Routes() []RouteInfo {
	out := make([]RouteInfo, len(r.routes))
	for i, rt := range r.routes {
		out[i] = rt.info()
	}
	return out
}

// Handler materializes routes (if needed) and returns the underlying engine.
func (r *Router) Handler() http.Handler {
	r.Build()
	return r.engine
}

// Build registers every recorded route into the gin engine with its final
// middleware/auth/permission chain. Idempotent; routes and middleware must be
// registered before the first Build.
func (r *Router) Build() {
	if r.built {
		return
	}
	r.built = true
	hasOptions := make(map[string]bool)
	for _, rt := range r.routes {
		if rt.method == http.MethodOptions {
			hasOptions[normalizePattern(rt.path)] = true
		}
	}
	for _, rt := range r.routes {
		r.engine.Handle(rt.method, rt.path, r.buildChain(*rt)...)
	}
	// Auto-register OPTIONS (204) for paths lacking an explicit OPTIONS route so
	// a CORS preflight reaches the middleware chain — gin 404s unmatched methods.
	// Keys use normalizePattern: gin keeps a separate radix tree per method, so
	// GET /users/:id and POST /users/:name may coexist — but registering both as
	// OPTIONS would collide on the wildcard name and panic.
	for _, rt := range r.routes {
		norm := normalizePattern(rt.path)
		if hasOptions[norm] {
			continue
		}
		hasOptions[norm] = true
		route := Route{
			method:  http.MethodOptions,
			path:    norm,
			handler: func(c *Context) { c.Status(http.StatusNoContent) },
		}
		r.engine.Handle(http.MethodOptions, norm, r.buildChain(route)...)
	}
}

// normalizePattern collapses :name/*name parameters to a canonical "_" so paths
// differing only in parameter names share one structure (and one OPTIONS entry).
func normalizePattern(path string) string {
	var b strings.Builder
	b.Grow(len(path))
	for i := 0; i < len(path); i++ {
		if path[i] != ':' && path[i] != '*' {
			b.WriteByte(path[i])
			continue
		}
		b.WriteByte(path[i])
		for i+1 < len(path) && path[i+1] != '/' {
			i++
		}
		b.WriteByte('_')
	}
	return b.String()
}

// HTTP verb registration. Each returns the Route for fluent chaining.
func (r *Router) GET(path string, h HandlerFunc) *Route    { return r.add(http.MethodGet, path, h, nil) }
func (r *Router) POST(path string, h HandlerFunc) *Route   { return r.add(http.MethodPost, path, h, nil) }
func (r *Router) PUT(path string, h HandlerFunc) *Route    { return r.add(http.MethodPut, path, h, nil) }
func (r *Router) PATCH(path string, h HandlerFunc) *Route  { return r.add(http.MethodPatch, path, h, nil) }
func (r *Router) DELETE(path string, h HandlerFunc) *Route { return r.add(http.MethodDelete, path, h, nil) }
func (r *Router) OPTIONS(path string, h HandlerFunc) *Route {
	return r.add(http.MethodOptions, path, h, nil)
}
func (r *Router) HEAD(path string, h HandlerFunc) *Route { return r.add(http.MethodHead, path, h, nil) }

// Upgrade registers a WebSocket route at path (GET handshake). The connection
// is upgraded after the auth/permission chain runs (JWT goes in the header or
// subprotocol, never the query); onConnect is invoked with the established
// connection, then the read/write pumps run until the connection closes.
func (r *Router) Upgrade(path string, onConnect func(*Context, *websocket.Connection)) *Route {
	return r.add(http.MethodGet, path, func(c *Context) {
		if r.ws == nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		conn, err := r.ws.Upgrade(c.Writer, c.Request, c.Identity())
		if err != nil {
			return // upgrade failed (e.g. not a WebSocket handshake)
		}
		onConnect(c, conn)
		r.ws.Run(conn) // blocks until the connection closes
	}, nil)
}

func (r *Router) add(method, path string, h HandlerFunc, groupMW []MiddlewareFunc) *Route {
	rt := &Route{
		method:     method,
		path:       path,
		handler:    h,
		middleware: append([]MiddlewareFunc{}, groupMW...),
	}
	r.routes = append(r.routes, rt)
	return rt
}

// buildChain assembles the gin handler chain in the documented fixed order:
// mountContext → global → (group+route) middleware → auth → perm → handler.
func (r *Router) buildChain(route Route) []gin.HandlerFunc {
	chain := []gin.HandlerFunc{r.mountContext()}
	chain = append(chain, r.wrapMW(r.global...)...)
	chain = append(chain, r.wrapMW(route.middleware...)...)
	if route.auth != AuthNone && r.authFactory != nil {
		chain = append(chain, r.wrap(r.authFactory(route.auth, route.guard)))
	}
	if len(route.permissions) > 0 && r.permFactory != nil {
		chain = append(chain, r.wrap(r.permFactory(route.permissions)))
	}
	chain = append(chain, r.wrap(route.handler))
	return chain
}

// mountContext creates/reuses the *Context, injects services, and stores it in
// the gin KV for the wrap adapters.
func (r *Router) mountContext() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := r.pool.Get().(*Context)
		ctx.reset(c)
		ctx.router = r
		if r.services != nil {
			r.services(ctx)
		}
		c.Set(contextInstanceKey, ctx)
		defer func() { r.pool.Put(ctx) }()
		c.Next()
	}
}

// wrap adapts a func(*Context) to a gin.HandlerFunc.
func (r *Router) wrap(fn func(*Context)) gin.HandlerFunc {
	return func(c *gin.Context) {
		fn(c.MustGet(contextInstanceKey).(*Context))
	}
}

// wrapMW adapts middleware to gin handlers.
func (r *Router) wrapMW(mws ...MiddlewareFunc) []gin.HandlerFunc {
	handlers := make([]gin.HandlerFunc, len(mws))
	for i, mw := range mws {
		handlers[i] = r.wrap(mw)
	}
	return handlers
}
