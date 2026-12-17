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
//
// An optional onFailure callback runs before the 401 response; when it returns
// false (e.g. RateLimiter.Check denied the request with 429) the failure
// response already written is kept and the middleware stops. This closes the
// user/ip+user rate-limit gap on protected routes without double-counting
// authenticated requests.
func AuthRequired(guards *auth.GuardRegistry, guard string, onFailure ...func(*router.Context) bool) router.MiddlewareFunc {
	m := guards.Get(guard)
	var failCheck func(*router.Context) bool
	if len(onFailure) > 0 {
		failCheck = onFailure[0]
	}
	return func(c *router.Context) {
		id, err := m.Parse(bearer(c.Request))
		if err != nil {
			if failCheck != nil && !failCheck(c) {
				c.Abort()
				return
			}
			c.Fail(http.ErrUnauthorized)
			c.Abort()
			return
		}
		c.Set(support.IdentityKey, id)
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
				c.Set(support.IdentityKey, id)
			}
		}
		c.Next()
	}
}

// Require returns middleware that checks the identity satisfies perms (all-of).
// Results are deduped per request via Context scopes; failure is 403.
func Require(authz auth.Authorizer, perms []string, onFailure ...func(*router.Context) bool) router.MiddlewareFunc {
	return func(c *router.Context) {
		allCached := len(perms) > 0
		for _, perm := range perms {
			if !c.HasScope(perm) {
				allCached = false
				break
			}
		}
		if allCached {
			c.Next()
			return
		}
		id := c.Identity()
		allowed, err := auth.CheckContext(c.Request.Context(), authz, id, perms)
		if err != nil {
			if len(onFailure) > 0 && onFailure[0] != nil && !onFailure[0](c) {
				c.Abort()
				return
			}
			e := *http.ErrInternal
			e.HTTP = nethttp.StatusServiceUnavailable
			e.Message = "permission check unavailable"
			e.Err = err
			c.Fail(&e)
			c.Abort()
			return
		}
		if !allowed {
			if len(onFailure) > 0 && onFailure[0] != nil && !onFailure[0](c) {
				c.Abort()
				return
			}
			c.Fail(http.ErrForbidden)
			c.Abort()
			return
		}
		for _, perm := range perms {
			c.AddScope(perm)
		}
		c.Next()
	}
}

// bearer extracts the token from an Authorization: Bearer header or, for
// WebSocket handshakes where browsers cannot set Authorization, from the
// Sec-WebSocket-Protocol subprotocol header. Supported forms:
//   - raw clients: "Bearer <token>" (contains a space)
//   - browsers: two valid HTTP protocol tokens "Bearer, <token>"
//   - browsers: a single JWT-shaped protocol token
func bearer(r *nethttp.Request) string {
	const prefix = "Bearer "
	if h := r.Header.Get("Authorization"); len(h) > len(prefix) && strings.EqualFold(h[:len(prefix)], prefix) {
		return h[len(prefix):]
	}
	var protocols []string
	for _, line := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, p := range strings.Split(line, ",") {
			if p = strings.TrimSpace(p); p != "" {
				protocols = append(protocols, p)
			}
		}
	}
	for _, p := range protocols {
		if len(p) > len(prefix) && strings.EqualFold(p[:len(prefix)], prefix) {
			return strings.TrimSpace(p[len(prefix):])
		}
	}
	for i, p := range protocols {
		if strings.EqualFold(p, "Bearer") && i+1 < len(protocols) {
			return protocols[i+1]
		}
	}
	for _, p := range protocols {
		if looksLikeJWT(p) {
			return p
		}
	}
	return ""
}

// looksLikeJWT reports whether s has the three dot-separated base64url parts
// of a JWT (so browsers can pass a single protocol token without spaces).
func looksLikeJWT(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		for _, ch := range p {
			if !(ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
				return false
			}
		}
	}
	return true
}
