package router

import (
	"context"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/support"
)

// Can reports whether the authenticated principal may perform action on the
// given resource instance. The identity comes from support.IdentityKey (set by
// the auth middleware) and the authorizer from support.AuthorizerKey injected
// by bootstrap; the decision delegates to auth.CanContext with the request
// context (registered Policy first, RBAC permission-code fallback). Provider
// errors/timeouts deny with false; use CanContext to inspect the error.
func (c *Context) Can(action string, resource any) bool {
	ok, _ := c.CanContext(nil, action, resource)
	return ok
}

// CanContext is the error-aware form of Can. A nil ctx uses the request
// context when available. Policy decisions have no error; RBAC fallback can
// return auth.ErrAuthorizerUnavailable for timeout/cancellation/provider
// failure while keeping fail-closed semantics.
func (c *Context) CanContext(ctx context.Context, action string, resource any) (bool, error) {
	id := c.Identity()
	if id == nil {
		return false, nil
	}
	var authorizer auth.Authorizer
	if v, ok := c.Get(support.AuthorizerKey); ok {
		authorizer, _ = v.(auth.Authorizer)
	}
	if ctx == nil {
		if c.Request != nil {
			ctx = c.Request.Context()
		} else {
			ctx = context.Background()
		}
	}
	if c.router != nil && c.router.policies != nil {
		return c.router.policies.CanContext(ctx, id, authorizer, action, resource)
	}
	return auth.CanContext(ctx, id, authorizer, action, resource)
}
