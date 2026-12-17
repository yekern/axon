package middleware

import (
	"strings"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/csrf"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/support"
)

// csrfSessionIDKey binds the CSRF token to the session ID, so Session.Regenerate
// (login/privilege elevation) invalidates the previous token and the next
// request rotates it.
const csrfSessionIDKey = csrf.SessionIDKey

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
// Safe methods ensure a token exists in the session (so forms/templates can
// render it). Unsafe methods read the token from the configured header (or the
// configured form field) and compare it in constant time; a mismatch returns
// 403. A CSRF token is rotated automatically after Session.Regenerate().
func CSRF(cfg config.CsrfConfig) router.MiddlewareFunc {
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
			c.Fail(axonhttp.ErrForbidden)
			c.Abort()
			return
		}
		if csrf.SafeMethod(c.Request.Method, safeMethods) {
			ensureCSRFToken(tokens, s)
			c.Next()
			return
		}
		stored := ensureCSRFToken(tokens, s)
		provided := c.GetHeader(headerName)
		if provided == "" {
			provided = c.PostForm(fieldName)
		}
		if !tokens.Verify(stored, provided) {
			c.Fail(axonhttp.ErrForbidden)
			c.Abort()
			return
		}
		c.Next()
	}
}

// ensureCSRFToken returns the session's CSRF token, generating a fresh token
// when none exists or when the session ID changed (Session.Regenerate).
func ensureCSRFToken(tokens *csrf.CSRF, s *session.Session) string {
	stored, _ := s.Get(csrf.SessionKey)
	tok, _ := stored.(string)
	bound, _ := s.Get(csrfSessionIDKey)
	sid, _ := bound.(string)
	if tok == "" || sid != s.ID() {
		tok = tokens.Token()
		s.Set(csrf.SessionKey, tok)
		s.Set(csrfSessionIDKey, s.ID())
	}
	return tok
}

func hasBearerAuth(header string) bool {
	const prefix = "Bearer "
	header = strings.TrimSpace(header)
	return len(header) > len(prefix) && strings.EqualFold(header[:len(prefix)], prefix)
}
