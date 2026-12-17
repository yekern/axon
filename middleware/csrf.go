package middleware

import (
	"strings"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/csrf"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
)

const (
	defaultCSRFHeader = "X-CSRF-Token"
	defaultCSRFField  = "_csrf"
)

var defaultCSRFSafeMethods = []string{"GET", "HEAD", "OPTIONS", "TRACE"}

// CSRF enforces synchronizer-token CSRF protection for session-backed unsafe
// requests. It is exempt for:
//   - routes marked Route.NoCSRF() (server callbacks, etc.);
//   - requests carrying an Authorization: Bearer header (stateless JWT APIs
//     are not cookie-authenticated and cannot be forged cross-site);
//   - configured safe methods (default GET/HEAD/OPTIONS/TRACE).
//
// Safe methods do not force a session or token: templates/forms generate one
// lazily via the view csrf helper, so anonymous API/404 requests stay stateless.
// Unsafe methods read the token from the configured header (or the configured
// form field) and compare it in constant time; a mismatch returns 403 without
// creating a session. A token is bound to the session ID and rotated after
// Session.Regenerate().
func CSRF(cfg config.CsrfConfig, onFailure ...func(*router.Context) bool) router.MiddlewareFunc {
	if !cfg.Enabled {
		return func(c *router.Context) { c.Next() }
	}
	headerName := cfg.HeaderName
	if headerName == "" {
		headerName = defaultCSRFHeader
	}
	fieldName := cfg.FieldName
	if fieldName == "" {
		fieldName = defaultCSRFField
	}
	safeMethods := cfg.SafeMethods
	if len(safeMethods) == 0 {
		safeMethods = defaultCSRFSafeMethods
	}
	tokens := &csrf.CSRF{}
	reject := func(c *router.Context) {
		if len(onFailure) > 0 && onFailure[0] != nil && !onFailure[0](c) {
			c.Abort()
			return
		}
		c.Fail(axonhttp.ErrForbidden)
		c.Abort()
	}
	return func(c *router.Context) {
		if c.GetBool(string(support.NoCSRFKey)) {
			c.Next()
			return
		}
		if hasBearerAuth(c.GetHeader("Authorization")) {
			c.Next()
			return
		}
		s := c.Session()
		if s == nil {
			// Without a session there is nowhere to store/verify the token;
			// fail closed for unsafe methods rather than silently disabling CSRF.
			if csrf.SafeMethod(c.Request.Method, safeMethods) {
				c.Next()
				return
			}
			reject(c)
			return
		}
		if csrf.SafeMethod(c.Request.Method, safeMethods) {
			c.Next()
			return
		}
		storedVal, _ := s.Get(csrf.SessionKey)
		stored, _ := storedVal.(string)
		boundVal, _ := s.Get(csrf.SessionIDKey)
		bound, _ := boundVal.(string)
		if stored == "" || bound != s.ID() {
			reject(c)
			return
		}
		provided := c.GetHeader(headerName)
		if provided == "" {
			provided = c.PostForm(fieldName)
		}
		if !tokens.Verify(stored, provided) {
			reject(c)
			return
		}
		c.Next()
	}
}

func hasBearerAuth(header string) bool {
	const prefix = "Bearer "
	header = strings.TrimSpace(header)
	return len(header) > len(prefix) && strings.EqualFold(header[:len(prefix)], prefix)
}
