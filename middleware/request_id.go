// Package middleware holds framework HTTP middleware. request-id and access
// logging are gin-native here: they operate below the router.Context wrapper
// and are assembled into the fixed middleware order by bootstrap (T8), which
// wraps them alongside the router-typed middleware.
package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/logger"
)

// RequestID reuses an incoming X-Request-ID header (or generates one), attaches
// it to the request context for logger correlation, and echoes it in the
// response header.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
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
