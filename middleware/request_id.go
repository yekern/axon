// Package middleware holds framework HTTP middleware.
package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/router"
)

// RequestID reuses an incoming X-Request-ID header (or generates one), attaches
// it to the request context for logger correlation, and echoes it in the
// response header.
func RequestID() router.MiddlewareFunc {
	return func(c *router.Context) {
		id := c.GetHeader("X-Request-ID")
		if id == "" {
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
