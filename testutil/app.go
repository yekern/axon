// Package testutil provides test-only helpers for applications built on axon:
// a lightweight HTTP harness around the framework router (with identity
// injection bypassing JWT) and an isolated sqlite TestDB helper. It is not a
// runtime Provider - testing.md.
package testutil

import (
	"context"
	"strings"
	"testing"

	"github.com/yekern/axon/config"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
)

// Option configures App.
type Option func(*appOptions)

type appOptions struct {
	cfg         *config.Config
	middleware  []router.MiddlewareFunc
	authFactory func(router.AuthMode, string) router.MiddlewareFunc
	permFactory func([]string) router.MiddlewareFunc
}

// WithConfig supplies the app config (used for router base URL, request body
// limit, and injected into the request KV as support.ConfigKey).
func WithConfig(cfg *config.Config) Option {
	return func(o *appOptions) { o.cfg = cfg }
}

// WithMiddleware appends global middleware to the harness router.
func WithMiddleware(mws ...router.MiddlewareFunc) Option {
	return func(o *appOptions) {
		for _, mw := range mws {
			if mw != nil {
				o.middleware = append(o.middleware, mw)
			}
		}
	}
}

// WithAuthFactory overrides the router's auth/permission middleware factories
// (for injecting JWT/authorizer stubs). A nil authFactory keeps the default
// WithAuth-aware factory; an optional permFactory overrides the default
// allow-all-authenticated permission factory.
func WithAuthFactory(
	authFactory func(router.AuthMode, string) router.MiddlewareFunc,
	permFactory ...func([]string) router.MiddlewareFunc,
) Option {
	return func(o *appOptions) {
		if authFactory != nil {
			o.authFactory = authFactory
		}
		if len(permFactory) > 0 && permFactory[0] != nil {
			o.permFactory = permFactory[0]
		}
	}
}

// App is a lightweight test application: a framework Router plus default stub
// auth/permission factories that cooperate with Request.WithAuth. Register
// routes on Router, then issue requests with GET/POST/PUT/DELETE.
type App struct {
	Router *router.Router
	Config *config.Config

	t *testing.T
}

// NewApp builds a lightweight test harness (no full bootstrap, no providers).
// (Go forbids a type and function sharing the name App, so the constructor is
// NewApp rather than the pseudocode App shown in testing.md.)
func NewApp(t *testing.T, opts ...Option) *App {
	t.Helper()
	o := &appOptions{
		authFactory: defaultAuthFactory,
		permFactory: defaultPermFactory,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}
	baseURL := ""
	if o.cfg != nil {
		baseURL = o.cfg.App.URL
	}
	r := router.NewRouter(baseURL)
	r.SetAuthFactories(o.authFactory, o.permFactory)
	if o.cfg != nil {
		cfg := o.cfg
		r.SetMaxBodyBytes(cfg.Server.MaxBodyBytes)
		r.SetServices(func(c *router.Context) { c.Set(support.ConfigKey, cfg) })
	}
	// Inject the WithAuth identity for every route (including .Perm()-only
	// routes where the auth factory never runs); auth factories only enforce
	// AuthRequired / custom auth policies.
	r.Use(func(c *router.Context) {
		if id := identityFromContext(c.Request.Context()); id != nil {
			c.Set(string(support.IdentityKey), id)
		}
		c.Next()
	})
	if o.cfg != nil && o.cfg.Server.MaxBodyBytes > 0 {
		r.Use(middleware.BodyLimit(o.cfg.Server.MaxBodyBytes))
	}
	r.Use(o.middleware...)
	return &App{Router: r, Config: o.cfg, t: t}
}

func defaultAuthFactory(mode router.AuthMode, _ string) router.MiddlewareFunc {
	return func(c *router.Context) {
		if mode == router.AuthRequired && c.Identity() == nil {
			c.Fail(axonhttp.ErrUnauthorized)
			c.Abort()
			return
		}
		c.Next()
	}
}

// defaultPermFactory is a stub authorizer: an authenticated identity passes
// every permission check; anonymous requests are denied. Tests needing deny
// semantics override it via WithAuthFactory.
func defaultPermFactory(_ []string) router.MiddlewareFunc {
	return func(c *router.Context) {
		if c.Identity() == nil {
			c.Fail(axonhttp.ErrForbidden)
			c.Abort()
			return
		}
		c.Next()
	}
}

// identityCtxKey stores a directly injected identity on the request context
// (bypassing JWT); the default auth factory reads it.
type identityCtxKey struct{}

func identityFromContext(ctx context.Context) *support.Identity {
	if ctx == nil {
		return nil
	}
	id, _ := ctx.Value(identityCtxKey{}).(*support.Identity)
	return id
}

// newMethodRequest builds a Request for method/path (path normalized to start
// with "/").
func (a *App) newMethodRequest(method, path string) *Request {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return &Request{
		app:    a,
		t:      a.t,
		method: method,
		path:   path,
		header: make(map[string][]string),
	}
}

// GET creates a GET request for path.
func (a *App) GET(path string) *Request { return a.newMethodRequest("GET", path) }

// POST creates a POST request for path.
func (a *App) POST(path string) *Request { return a.newMethodRequest("POST", path) }

// PUT creates a PUT request for path.
func (a *App) PUT(path string) *Request { return a.newMethodRequest("PUT", path) }

// DELETE creates a DELETE request for path.
func (a *App) DELETE(path string) *Request { return a.newMethodRequest("DELETE", path) }
