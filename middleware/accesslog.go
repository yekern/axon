package middleware

import (
	"time"

	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/router"
)

// AccessLog records method/path/status/latency/client-ip (with the request id
// from context) via a defer so panics recovered upstream are still logged. It
// never logs Authorization/Cookie headers or the request body; the query string
// is included with sensitive tokens masked.
func AccessLog() router.MiddlewareFunc {
	return func(c *router.Context) {
		start := time.Now()
		defer func() {
			logger.WithContext(c.Request.Context()).Info("access",
				zap.String("method", c.Request.Method),
				zap.String("path", c.Request.URL.Path),
				zap.String("query", logger.Mask(c.Request.URL.RawQuery)),
				zap.Int("status", c.Writer.Status()),
				zap.Duration("latency", time.Since(start)),
				zap.String("client_ip", c.ClientIP()),
			)
		}()
		c.Next()
	}
}
