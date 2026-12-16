package middleware

import (
	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/support"
)

// Session installs the session manager in the request KV, ensures a session
// exists (creating one when the request has no cookie), and persists it after
// the handler chain completes (refreshing TTL and writing the cookie).
func Session(mgr *session.Manager) router.MiddlewareFunc {
	return func(c *router.Context) {
		if mgr == nil {
			c.Next()
			return
		}
		c.Set(string(support.SessionKey), mgr)
		s := mgr.From(c.Context)
		c.Next()
		if err := mgr.Save(c.Context, s); err != nil {
			logger.WithContext(c.Request.Context()).Error("session save failed", zap.Error(err))
		}
	}
}
