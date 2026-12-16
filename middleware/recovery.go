package middleware

import (
	nethttp "net/http"

	"go.uber.org/zap"

	"github.com/yekern/axon/http"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/router"
)

// Recovery catches a panic anywhere in the chain, logs it with a stack trace,
// and responds with the ErrInternal envelope. The stack and panic details are
// never leaked to the client (core-architecture §5).
func Recovery() router.MiddlewareFunc {
	return func(c *router.Context) {
			defer func() {
				if r := recover(); r != nil {
					logger.L().Error("panic recovered",
						zap.Any("panic", r),
						zap.Stack("stack"),
						zap.String("request_id", c.RequestID()),
					)
					c.Abort()
					// If the handler already committed a response, the status is
					// fixed and appending the envelope would corrupt the body —
					// log only in that case.
					if !c.Writer.Written() {
						c.JSON(nethttp.StatusInternalServerError, http.ErrorEnvelope(http.ErrInternal, c.RequestID(), nil))
					}
				}
			}()
		c.Next()
	}
}
