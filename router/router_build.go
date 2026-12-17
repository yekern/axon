package router

import (
	"fmt"
	"net/http"
	"strings"
)

// Validate checks route metadata and middleware wiring without mutating the gin
// engine. Build calls it before registering routes; Bootstrap uses it for an
// early, error-returning startup check.
func (r *Router) Validate() error {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	return r.validateLocked()
}

func (r *Router) validateLocked() error {
	seenPath := make(map[string]bool, len(r.routes))
	seenName := make(map[string]string, len(r.routes))
	for _, rt := range r.routes {
		if rt.raw && (rt.auth != AuthNone || rt.guard != "" || len(rt.permissions) > 0 || len(rt.middleware) > 0) {
			return fmt.Errorf("router: raw route %s %s cannot declare auth, guard, permissions, or route middleware", rt.method, rt.path)
		}
		if rt.auth != AuthNone && r.authFactory == nil {
			return fmt.Errorf("router: route %s %s requires auth but no auth factory is configured", rt.method, rt.path)
		}
		if len(rt.permissions) > 0 && r.permFactory == nil {
			return fmt.Errorf("router: route %s %s requires permissions but no permission factory is configured", rt.method, rt.path)
		}
		key := rt.method + " " + rt.path
		if seenPath[key] {
			return fmt.Errorf("router: duplicate route %s %s", rt.method, rt.path)
		}
		seenPath[key] = true
		if rt.name != "" {
			if prev, ok := seenName[rt.name]; ok {
				return fmt.Errorf("router: duplicate route name %q (%s and %s)", rt.name, prev, key)
			}
			seenName[rt.name] = key
		}
	}
	return nil
}

// Build validates and registers every recorded route into the gin engine with
// its final middleware/auth/permission chain. Idempotent and concurrency-safe;
// routes and middleware must be registered before the first Build. The returned
// error covers invalid route contracts, missing factories, duplicate routes,
// and gin radix-tree conflicts; registration panics are converted to errors.
func (r *Router) Build() error {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	if r.built {
		return nil
	}
	if r.buildErr != nil {
		return r.buildErr
	}
	if err := r.validateLocked(); err != nil {
		r.buildErr = err
		return err
	}
	if err := r.registerRoutesLocked(); err != nil {
		r.buildErr = err
		return err
	}
	r.built = true
	return nil
}

func (r *Router) registerRoutesLocked() (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("router: build routes: %v", p)
		}
	}()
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
	return nil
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
