package middleware

import (
	nethttp "net/http"
	"strings"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/http"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
)

// AuthRequired returns middleware that requires a valid access token from the
// named guard ("" → default). On success the identity is injected into the
// request KV (c.Identity() reads it); on failure it responds 401 and aborts.
func AuthRequired(guards *auth.GuardRegistry, guard string) router.MiddlewareFunc {
	m := guards.Get(guard)
	return func(c *router.Context) {
		id, err := m.Parse(bearer(c.Request))
		if err != nil {
			c.Fail(http.ErrUnauthorized)
			c.Abort()
			return
		}
		c.Set(string(support.IdentityKey), id)
		c.Next()
	}
}

// AuthOptional returns middleware that authenticates via the named guard when
// a valid token is present and otherwise continues anonymously (never 401).
func AuthOptional(guards *auth.GuardRegistry, guard string) router.MiddlewareFunc {
	m := guards.Get(guard)
	return func(c *router.Context) {
		if token := bearer(c.Request); token != "" {
			if id, err := m.Parse(token); err == nil {
				c.Set(string(support.IdentityKey), id)
			}
		}
		c.Next()
	}
}

// Require returns middleware that checks the identity satisfies perms (all-of).
// Results are deduped per request via Context scopes; failure is 403.
func Require(authz auth.Authorizer, perms []string) router.MiddlewareFunc {
	key := strings.Join(perms, ",")
	return func(c *router.Context) {
		if c.HasScope(key) {
			c.Next()
			return
		}
		id := c.Identity()
		if id == nil || !authz.Check(id, perms) {
			c.Fail(http.ErrForbidden)
			c.Abort()
			return
		}
		c.AddScope(key)
		c.Next()
	}
}

// bearer extracts the token from an Authorization: Bearer header or, for
// WebSocket handshakes where browsers cannot set Authorization, from the
// Sec-WebSocket-Protocol subprotocol header ("Bearer <token>").
func bearer(r *nethttp.Request) string {
	const prefix = "Bearer "
	if h := r.Header.Get("Authorization"); len(h) > len(prefix) && strings.EqualFold(h[:len(prefix)], prefix) {
		return h[len(prefix):]
	}
	for _, p := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		p = strings.TrimSpace(p)
		if len(p) > len(prefix) && strings.EqualFold(p[:len(prefix)], prefix) {
			return p[len(prefix):]
		}
	}
	return ""
}
