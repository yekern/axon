// Package routerwire owns HTTP router construction, fixed middleware order,
// route validation, health routes and API docs runtime wiring. It must not
// import the public bootstrap package or internal capability assembly.
package routerwire

import (
	"fmt"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
	"github.com/yekern/axon/tracing"
)

// Defaults carries framework-built runtime dependencies needed by router
// finalization without importing the assembly package.
type Defaults struct {
	UserLimiter *middleware.RateLimiter
}

// CreateRouter builds the router (fixed middleware) before business providers
// mount routes (core-architecture §3 step 4).
func CreateRouter(app *axon.Application, traceInst *tracing.Instance) error {
	cfg := app.Config()
	r := router.NewRouter(cfg.App.URL)
	r.SetPolicyRegistry(app.PolicyRegistry())
	r.SetMaxBodyBytes(cfg.Server.MaxBodyBytes)
	if err := r.SetTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		return fmt.Errorf("bootstrap: invalid server.trusted_proxies: %w", err)
	}
	// Fixed framework middleware (middleware.md §1), registered before provider
	// assembly so business middleware registered later runs after them. The
	// outermost scope middleware binds this Application's logger/tracer to the
	// request context so concurrent Applications never share request routing.
	r.Use(func(c *router.Context) {
		ctx := c.Request.Context()
		if l := app.Logger(); l != nil {
			ctx = logger.WithLogger(ctx, l)
		}
		if traceInst != nil && traceInst.Enabled() {
			ctx = tracing.WithProvider(ctx, traceInst.Provider())
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.Use(middleware.AccessLog())
	r.Use(middleware.Recovery())
	r.Use(middleware.RequestID())
	if traceInst != nil && traceInst.Enabled() {
		r.Use(middleware.Tracing())
	}
	r.Use(middleware.CORS(cfg.Cors))
	r.Use(middleware.BodyLimit(cfg.Server.MaxBodyBytes))
	r.Use(middleware.Lang(cfg.I18n.Default))
	app.SetRouter(r)
	return nil
}

// FinalizeRouter applies auth factories, the websocket hub, rate limiting,
// health routes and API docs routes after business providers have run.
func FinalizeRouter(app *axon.Application, defaults Defaults) error {
	r := app.Router()

	userLimiter := defaults.UserLimiter
	if userLimiter != nil {
		// user/ip+user rate limiting needs the authenticated identity, so it
		// runs in the post-auth slot. Auth/permission failures use the IP
		// fallback bucket so pre-auth rejections are throttled without
		// double-counting authenticated requests.
		r.SetPostAuth(userLimiter.Middleware())
	}

	if app.JWT() != nil {
		authz := app.Authorizer()
		r.SetAuthFactories(
			func(mode router.AuthMode, guard string) router.MiddlewareFunc {
				switch mode {
				case router.AuthRequired:
					if userLimiter != nil {
						return middleware.AuthRequired(app.JWT(), guard, userLimiter.CheckFallback)
					}
					return middleware.AuthRequired(app.JWT(), guard)
				case router.AuthOptional:
					return middleware.AuthOptional(app.JWT(), guard)
				default:
					return nil
				}
			},
			func(perms []string) router.MiddlewareFunc {
				var failure []func(*router.Context) bool
				if userLimiter != nil {
					failure = append(failure, userLimiter.CheckFallback)
				}
				return middleware.Require(authz, perms, failure...)
			},
		)
	}

	// websocket hub (created in assemble; wired here for Upgrade routes).
	r.SetWebSocket(app.WebSocket())

	// Localization manager for Context.T and Fail MsgID lookup.
	r.SetI18n(app.I18n())
	// Struct validator for Context.BindAndValidate.
	r.SetValidator(app.Validator())

	// Per-request service injection (core-architecture §4.1): bootstrap provides
	// the injector that stores resolved singletons into the request KV.
	r.SetServices(func(c *router.Context) {
		c.Set(support.DBKey, app.DB())
		c.Set(support.CacheKey, app.Cache())
		c.Set(support.RedisKey, app.Redis())
		c.Set(support.LoggerKey, app.Logger())
		c.Set(support.ConfigKey, app.Config())
		c.Set(support.AuthorizerKey, app.Authorizer())
		c.Set(support.CookieKey, app.Cookie())
		c.Set(support.ViewKey, app.View())
	})

	registerHealthRoutes(app, r)
	if err := registerAPIDocs(app); err != nil {
		return fmt.Errorf("bootstrap: api docs: %w", err)
	}
	return nil
}

func registerHealthRoutes(app *axon.Application, r *router.Router) {
	// Raw routes: probes bypass session/CSRF/rate limiting/access logging so
	// they are side-effect-free and never throttled (kubelet probes from one
	// node IP can otherwise exhaust the global rate limit).
	r.GET("/healthz", func(c *router.Context) {
		c.Status(200)
	}).Raw()
	r.GET("/readyz", func(c *router.Context) {
		if failures := app.RunProbes(); len(failures) > 0 {
			details := make(map[string]string, len(failures))
			for name, err := range failures {
				details[name] = err.Error()
			}
			c.JSON(503, gin.H{"status": "unready", "checks": details})
			return
		}
		c.Status(200)
	}).Raw()
}

// ValidateRoutes cross-checks route guards against the JWT registry so a
// .Guard("typo") fails startup with an error instead of panicking inside Build.
func ValidateRoutes(app *axon.Application) error {
	routes := app.Router().Routes()
	// Fail fast on duplicate method+path registrations or duplicate route
	// names (both would otherwise panic inside gin Build or make URL
	// generation ambiguous at serve time).
	seenPath := make(map[string]bool, len(routes))
	seenName := make(map[string]string, len(routes))
	for _, rt := range routes {
		key := rt.Method + " " + rt.Path
		if seenPath[key] {
			return fmt.Errorf("bootstrap: duplicate route %s %s", rt.Method, rt.Path)
		}
		seenPath[key] = true
		if rt.Name != "" {
			if prev, ok := seenName[rt.Name]; ok {
				return fmt.Errorf("bootstrap: duplicate route name %q (%s and %s)", rt.Name, prev, key)
			}
			seenName[rt.Name] = key
		}
	}
	reg := app.JWT()
	if reg == nil {
		return nil
	}
	known := map[string]bool{}
	for _, name := range reg.Names() {
		known[name] = true
	}
	for _, rt := range routes {
		if rt.Guard != "" && !known[rt.Guard] {
			return fmt.Errorf("bootstrap: route %s %s references unknown jwt guard %q", rt.Method, rt.Path, rt.Guard)
		}
	}
	return nil
}
