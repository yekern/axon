package middleware

import (
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
)

// AccessLog records method/path/status/latency/client-ip (with the request id
// from context). It never logs Authorization/Cookie headers or the request
// body; the query string is included with sensitive tokens masked.
func AccessLog() gin.HandlerFunc {
	return func(c *gin.Context) {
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
