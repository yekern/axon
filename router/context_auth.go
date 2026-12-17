package router

import (
	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/support"
)

// Can reports whether the authenticated principal may perform action on the
// given resource instance. The identity comes from the request KV (set by the
// auth middleware) and the authorizer from bootstrap's service injector
// ("authorizer"); the decision delegates to auth.Can (registered Policy first,
// RBAC permission-code fallback). Unauthenticated requests return false.
func (c *Context) Can(action string, resource any) bool {
	id := c.Identity()
	if id == nil {
		return false
	}
	var authorizer auth.Authorizer
	if v, ok := c.Get(string(support.AuthorizerKey)); ok {
		authorizer, _ = v.(auth.Authorizer)
	}
	return auth.Can(id, authorizer, action, resource)
}
