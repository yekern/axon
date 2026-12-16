// Package middleware holds framework HTTP middleware.
package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"time"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/router"
)

// requestIDRe is the character whitelist for a trusted incoming X-Request-ID.
var requestIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// RequestID reuses an incoming X-Request-ID header (or generates one), attaches
// it to the request context for logger correlation, and echoes it in the
// response header. An incoming value is trusted only if it is ≤64 chars of a
// safe charset — otherwise a fresh ID is generated, so an untrusted client
// cannot inject log/response content or force a huge duplicated value.
func RequestID() router.MiddlewareFunc {
	return func(c *router.Context) {
		id := c.GetHeader("X-Request-ID")
		if !requestIDRe.MatchString(id) {
			id = newRequestID()
		}
		c.Request = c.Request.WithContext(logger.WithRequestID(c.Request.Context(), id))
		c.Header("X-Request-ID", id)
		c.Next()
	}
}

func newRequestID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
