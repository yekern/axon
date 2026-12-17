// Package csrf is a leaf package providing the synchronizer-token primitive:
// random hex token generation and constant-time verification. Session storage
// and HTTP enforcement live in middleware/csrf.go - session.md §2.
package csrf

import (
	"crypto/subtle"
	"strings"

	"github.com/yekern/axon/crypt"
)

// SessionKey is the session value key holding the current CSRF token.
const SessionKey = "_csrf_token"

// SessionIDKey is the session value key binding the CSRF token to the session
// ID (rotated together with Session.Regenerate).
const SessionIDKey = "_csrf_sid"

// tokenBytes is the entropy size of a CSRF token (hex-encoded to 64 chars).
const tokenBytes = 32

// CSRF is a stateless token generator/verifier.
type CSRF struct{}

// Token returns a 32-byte random token hex-encoded (64 hex characters). On an
// unrecoverable randomness failure it returns "" (Verify always rejects empty
// tokens, so the failure is fail-closed).
func (c *CSRF) Token() string {
	tok, err := crypt.RandomHex(tokenBytes)
	if err != nil {
		return ""
	}
	return tok
}

// Verify compares the stored and provided tokens in constant time. Empty values
// or different lengths never match.
func (c *CSRF) Verify(stored, provided string) bool {
	if stored == "" || provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(stored), []byte(provided)) == 1
}

// SafeMethod reports whether method is in safeMethods (case-insensitive). Safe
// methods skip CSRF verification because they must not mutate state.
func SafeMethod(method string, safeMethods []string) bool {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		return false
	}
	for _, m := range safeMethods {
		if strings.ToUpper(strings.TrimSpace(m)) == method {
			return true
		}
	}
	return false
}
