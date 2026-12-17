package router

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/i18n"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/support"
	"github.com/yekern/axon/validate"
	"github.com/yekern/axon/websocket"
)

// Router wraps a gin.Engine with typed Context handling, route metadata and
// fluent auth/permission chaining. Routes are recorded and materialized into
// the engine at Build time, so the fluent chain (GET(...).Auth().Perm(...))
// can mutate a route before it is built.
type Router struct {
	engine  *gin.Engine
	baseURL string // app.url

	global   []MiddlewareFunc
	postAuth []MiddlewareFunc // runs after auth/perm, before the handler
	routes   []*Route

	authFactory func(AuthMode, string) MiddlewareFunc
	permFactory func([]string) MiddlewareFunc

	services func(*Context) // per-request service injector (bootstrap)

	beforeRouting []func(*http.Request) // request rewriters run before gin matches the route (e.g. method override)
	maxBodyBytes  int64                 // pre-routing body limit (0 = unlimited; route-chain BodyLimit still applies)
	fallback      HandlerFunc           // unmatched GET/HEAD handler (Fallback)
	ws            *websocket.Manager    // websocket hub (set via SetWebSocket)
	i18n          *i18n.Manager         // localization (set via SetI18n)
	validator     *validate.Validator   // struct validation (set via SetValidator)
	pool          sync.Pool
	buildMu       sync.Mutex
	built         bool
}

// NewRouter creates a Router over a bare gin engine (no default middleware;
// bootstrap assembles the fixed order, middleware.md §1).
func NewRouter(baseURL string) *Router {
	r := &Router{
		engine:    gin.New(),
		baseURL:   baseURL,
		validator: validate.New(nil),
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

// UseBeforeRouting registers request rewriters that run before gin matches the
// route (e.g. middleware.MethodOverride). They receive only *http.Request and
// must not write responses. Register before Build.
func (r *Router) UseBeforeRouting(rewriters ...func(*http.Request)) {
	for _, fn := range rewriters {
		if fn != nil {
			r.beforeRouting = append(r.beforeRouting, fn)
		}
	}
}

// SetMaxBodyBytes bounds request bodies read by pre-routing handlers and
// rejects oversized known-length requests with 413 before any parsing. The
// route-chain BodyLimit middleware keeps enforcing the same limit for matched
// routes. Call before Build.
func (r *Router) SetMaxBodyBytes(n int64) {
	r.maxBodyBytes = n
}

// SetServices injects the per-request service injector (bootstrap provides it;
// it stores app.DB()/app.Cache()/… into the request KV).
func (r *Router) SetServices(fn func(*Context)) {
	r.services = fn
}

// SetPostAuth registers middleware that runs after the auth/permission chain
// and before the handler. This is for middleware that needs the authenticated
// identity (e.g. user-keyed rate limiting), which the global/route slots —
// running before auth — cannot see.
func (r *Router) SetPostAuth(mws ...MiddlewareFunc) {
	r.postAuth = append(r.postAuth, mws...)
}

// SetWebSocket wires the websocket hub for Upgrade routes.
func (r *Router) SetWebSocket(m *websocket.Manager) {
	r.ws = m
}

// SetI18n wires the localization manager for Context.T and Fail MsgID lookup.
func (r *Router) SetI18n(m *i18n.Manager) {
	r.i18n = m
}

// SetValidator wires the struct validator for Context.BindAndValidate.
func (r *Router) SetValidator(v *validate.Validator) {
	r.validator = v
}

// SetTrustedProxies configures the gin engine's trusted proxy list (for
// correct ClientIP behind a reverse proxy). Must be called before Build.
func (r *Router) SetTrustedProxies(proxies []string) error {
	return r.engine.SetTrustedProxies(proxies)
}

// Routes returns the registered route metadata, in registration order.
func (r *Router) Routes() []RouteInfo {
	out := make([]RouteInfo, len(r.routes))
	for i, rt := range r.routes {
		out[i] = rt.info()
	}
	return out
}

// Handler materializes routes (if needed) and returns the HTTP handler. When
// pre-routing request rewriters are registered (e.g. MethodOverride), they run
// before gin matches the route so they can rewrite the request method; bodies
// read by them are bounded by SetMaxBodyBytes and panics are recovered.
func (r *Router) Handler() http.Handler {
	r.Build()
	engine := r.engine
	pre := append([]func(*http.Request){}, r.beforeRouting...)
	maxBody := r.maxBodyBytes
	if len(pre) == 0 && maxBody <= 0 {
		return engine
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				logger.WithContext(req.Context()).Error("router: before-routing panic",
					zap.Any("panic", p), zap.Stack("stack"))
				writeRouterError(w, axonhttp.ErrInternal)
			}
		}()
		if maxBody > 0 {
			if req.Body != nil {
				// Wrap even when Content-Length is already known oversized so
				// Raw routes cannot read unbounded bodies.
				req.Body = http.MaxBytesReader(w, req.Body, maxBody)
			}
			if req.ContentLength > maxBody {
				// Skip pre-routing body parsers (they would waste work). The
				// route-chain size guard rejects with 413 before global
				// middleware (deliberately avoiding CORS/session/log work).
				engine.ServeHTTP(w, req)
				return
			}
		}
		for _, fn := range pre {
			fn(req)
		}
		engine.ServeHTTP(w, req)
	})
}

func writeRouterError(w http.ResponseWriter, err *axonhttp.Error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(err.HTTPStatus())
	_ = json.NewEncoder(w).Encode(axonhttp.ErrorEnvelope(err, "", nil))
}

// Build registers every recorded route into the gin engine with its final
// middleware/auth/permission chain. Idempotent and concurrency-safe; routes and
// middleware must be registered before the first Build.
func (r *Router) Build() {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	if r.built {
		return
	}
	// Fail fast when a protected route has no auth/permission factory wired —
	// otherwise .Auth()/.Perm() routes would silently serve anonymously.
	for _, rt := range r.routes {
		if rt.auth != AuthNone && r.authFactory == nil {
			panic("router: route has .Auth() but no auth factory (call SetAuthFactories)")
		}
		if len(rt.permissions) > 0 && r.permFactory == nil {
			panic("router: route has .Perm() but no permission factory (call SetAuthFactories)")
		}
	}
	for _, rt := range r.routes {
		if rt.raw {
			r.engine.Handle(rt.method, rt.path, r.wrapRaw(rt.handler))
			continue
		}
		r.engine.Handle(rt.method, rt.path, r.buildChain(*rt)...)
	}
	r.registerPreflightOptions()
	fallback := r.fallback
	terminal := func(c *Context) {
		if fallback != nil && (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) {
			fallback(c)
			return
		}
		c.String(http.StatusNotFound, "404 page not found")
	}
	// Always run unmatched requests through the global middleware chain so
	// CORS headers, request-id, access logs, recovery, and body limits apply to
	// 404s and CORS preflights too.
	r.engine.NoRoute(r.buildChain(Route{method: http.MethodGet, path: "<no-route>", handler: terminal})...)
	r.built = true
}

// registerPreflightOptions auto-registers an OPTIONS(204) route for every path
// that has a non-OPTIONS route but no explicit OPTIONS route, so a CORS
// preflight reaches the middleware chain (gin 404s unmatched methods). Param
// names are normalized to a placeholder so GET /users/:id and POST /users/:name
// map to one OPTIONS route without a wildcard-name conflict in gin's OPTIONS
// tree. Explicit OPTIONS routes win: a normalized path already present is not
// re-registered, and no root catch-all is used (a catch-all would panic when
// an explicit OPTIONS route has a static/param segment).
func (r *Router) registerPreflightOptions() {
	has := map[string]bool{}
	wildcardPrefixes := map[string]bool{}
	for _, rt := range r.routes {
		if rt.raw {
			continue
		}
		norm := normalizePattern(rt.path)
		if rt.method == http.MethodOptions {
			has[norm] = true
		}
		if i := strings.Index(norm, "/*"); i >= 0 {
			wildcardPrefixes[norm[:i]] = true
		}
	}
	handler := func(c *Context) { c.Status(http.StatusNoContent) }
	for _, rt := range r.routes {
		if rt.method == http.MethodOptions || rt.raw {
			continue
		}
		norm := normalizePattern(rt.path)
		if has[norm] {
			continue
		}
		// A catch-all and static/param siblings under the same prefix would
		// collide in gin's per-method tree. Skip synthesizing OPTIONS there;
		// CORS preflights still reach the global chain through NoRoute.
		conflict := false
		for prefix := range wildcardPrefixes {
			if strings.HasPrefix(norm, prefix+"/") || strings.HasPrefix(norm, prefix+"*") {
				conflict = true
				break
			}
		}
		if conflict {
			continue
		}
		has[norm] = true
		r.engine.Handle(http.MethodOptions, norm, r.buildChain(Route{
			method:  http.MethodOptions,
			path:    norm,
			handler: handler,
		})...)
	}
}

// normalizePattern replaces :name/*name wildcards with a canonical placeholder
// so paths that differ only in param names map to one preflight route.
func normalizePattern(path string) string {
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		if (path[i] == ':' || path[i] == '*') && (i == 0 || path[i-1] == '/') {
			b.WriteByte(path[i])
			for i+1 < len(path) && path[i+1] != '/' {
				i++
			}
			b.WriteByte('_')
			continue
		}
		b.WriteByte(path[i])
	}
	return b.String()
}

// HTTP verb registration. Each returns the Route for fluent chaining.
func (r *Router) GET(path string, h HandlerFunc) *Route  { return r.add(http.MethodGet, path, h, nil) }
func (r *Router) POST(path string, h HandlerFunc) *Route { return r.add(http.MethodPost, path, h, nil) }
func (r *Router) PUT(path string, h HandlerFunc) *Route  { return r.add(http.MethodPut, path, h, nil) }
func (r *Router) PATCH(path string, h HandlerFunc) *Route {
	return r.add(http.MethodPatch, path, h, nil)
}
func (r *Router) DELETE(path string, h HandlerFunc) *Route {
	return r.add(http.MethodDelete, path, h, nil)
}
func (r *Router) OPTIONS(path string, h HandlerFunc) *Route {
	return r.add(http.MethodOptions, path, h, nil)
}
func (r *Router) HEAD(path string, h HandlerFunc) *Route { return r.add(http.MethodHead, path, h, nil) }

// Upgrade registers a WebSocket route at path (GET handshake). The connection
// is upgraded after the auth/permission chain runs (JWT goes in the header or
// subprotocol, never the query); onConnect is invoked with the established
// connection, then the read/write pumps run until the connection closes.
func (r *Router) Upgrade(path string, onConnect func(*Context, *websocket.Connection)) *Route {
	rt := r.add(http.MethodGet, path, func(c *Context) {
		if r.ws == nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		conn, err := r.ws.Upgrade(c.Writer, c.Request, c.Identity())
		if err != nil {
			return // upgrade failed (e.g. not a WebSocket handshake)
		}
		defer func() {
			if p := recover(); p != nil {
				// Setup failed after upgrade: close/unregister instead of leaking
				// an open socket with no pumps running.
				conn.Close()
				panic(p)
			}
		}()
		onConnect(c, conn)
		r.ws.Run(conn) // blocks until the connection closes
	}, nil)
	rt.upgrade = true
	return rt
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
// mountContext → global → body limit → (group+route) middleware → auth → perm
// → post-auth → handler.
func (r *Router) buildChain(route Route) []gin.HandlerFunc {
	chain := []gin.HandlerFunc{r.mountContext()}
	if route.noCSRF || route.auth == AuthRequired {
		// Mark before global middleware runs: Route.NoCSRF() opt-outs and
		// AuthRequired routes (JWT Bearer auth cannot be forged cross-site;
		// missing/invalid tokens must reach AuthRequired -> 401/rate-limit
		// rather than being rejected early by CSRF -> 403).
		chain = append(chain, func(c *gin.Context) {
			c.Set(string(support.NoCSRFKey), true)
		})
	}
	if r.maxBodyBytes > 0 {
		// Reject known-oversized bodies before any global middleware can read
		// them (Handler skips MaxBytesReader wrapping for those requests).
		maxBody := r.maxBodyBytes
		chain = append(chain, r.wrap(func(c *Context) {
			if c.Request.ContentLength > maxBody {
				c.Fail(axonhttp.ErrPayloadTooLarge)
				c.Abort()
				return
			}
			c.Next()
		}))
	}
	chain = append(chain, r.wrapMW(r.global...)...)
	chain = append(chain, r.wrapMW(route.middleware...)...)
	if route.auth != AuthNone && r.authFactory != nil {
		chain = append(chain, r.wrap(r.authFactory(route.auth, route.guard)))
	}
	if len(route.permissions) > 0 && r.permFactory != nil {
		chain = append(chain, r.wrap(r.permFactory(route.permissions)))
	}
	chain = append(chain, r.wrapMW(r.postAuth...)...)
	chain = append(chain, r.wrap(route.handler))
	return chain
}

// mountContext creates/reuses the *Context, injects services, and stores it in
// the gin KV for the wrap adapters.
func (r *Router) mountContext() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := r.pool.Get().(*Context)
		defer func() { r.pool.Put(ctx) }() // registered first: never leak on injector panic
		ctx.reset(c)
		ctx.router = r
		if r.services != nil {
			r.services(ctx)
		}
		c.Set(support.ContextInstanceKey, ctx)
		c.Next()
	}
}

// wrap adapts a func(*Context) to a gin.HandlerFunc.
func (r *Router) wrap(fn func(*Context)) gin.HandlerFunc {
	return func(c *gin.Context) {
		fn(c.MustGet(support.ContextInstanceKey).(*Context))
	}
}

// wrapRaw adapts a raw route handler (bypasses mountContext and the global
// middleware chain, e.g. health probes that must not create sessions or count
// against rate limits).
func (r *Router) wrapRaw(fn func(*Context)) gin.HandlerFunc {
	return func(c *gin.Context) {
		fn(&Context{Context: c, router: r})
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
