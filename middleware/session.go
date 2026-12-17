package middleware

import (
	"sync"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/support"
)

// Session installs the session manager in the request KV and lazily resolves
// the request session. Nothing is persisted or written to Set-Cookie unless
// the session is marked dirty (Set/Delete/Touch/Regenerate/Destroy or CSRF
// token generation) before the response is written.
func Session(mgr *session.Manager) router.MiddlewareFunc {
	return SessionProvider(func() *session.Manager { return mgr })
}

// SessionProvider is Session with a per-request manager getter. Bootstrap uses
// it so a business provider's app.SetSession override takes effect on the
// already-registered middleware.
func SessionProvider(provider func() *session.Manager) router.MiddlewareFunc {
	return func(c *router.Context) {
		var mgr *session.Manager
		if provider != nil {
			mgr = provider()
		}
		if mgr == nil {
			c.Next()
			return
		}
		c.Set(string(support.SessionKey), mgr)
		s := mgr.From(c.Context)
		// Defer the refresh-cookie write until headers are about to flush so it
		// can verify the session is still valid after concurrent requests.
		c.Writer = &sessionResponseWriter{
			ResponseWriter: c.Writer,
			sync:           func() { mgr.SyncCookie(c.Context, s) },
		}
		c.Next()
		if err := mgr.Save(c.Context, s); err != nil {
			logger.WithContext(c.Request.Context()).Error("session save failed", zap.Error(err))
		}
	}
}

// sessionResponseWriter runs a one-time hook before the first response write or
// flush so the session cookie reflects concurrent invalidation.
type sessionResponseWriter struct {
	gin.ResponseWriter
	once sync.Once
	sync func()
}

func (w *sessionResponseWriter) runSync() {
	if w.sync != nil {
		w.once.Do(w.sync)
	}
}

func (w *sessionResponseWriter) WriteHeader(code int) {
	w.runSync()
	w.ResponseWriter.WriteHeader(code)
}

func (w *sessionResponseWriter) WriteHeaderNow() {
	w.runSync()
	w.ResponseWriter.WriteHeaderNow()
}

func (w *sessionResponseWriter) Write(b []byte) (int, error) {
	w.runSync()
	return w.ResponseWriter.Write(b)
}

func (w *sessionResponseWriter) WriteString(s string) (int, error) {
	w.runSync()
	return w.ResponseWriter.WriteString(s)
}

func (w *sessionResponseWriter) Flush() {
	w.runSync()
	w.ResponseWriter.Flush()
}
