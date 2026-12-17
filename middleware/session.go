package middleware

import (
	nethttp "net/http"
	"sync"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	axhttp "github.com/yekern/axon/http"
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
		s, err := mgr.FromWithError(c.Context)
		if err != nil {
			failSessionUnavailable(c, err)
			return
		}
		c.Set(string(support.SessionKey), mgr)
		// Persist and emit the cookie in the pre-write hook so a cookie is
		// never sent before the new session state is durably stored. A failed
		// store/read replaces the handler response with an explicit 503.
		w := &sessionResponseWriter{
			ResponseWriter: c.Writer,
			sync:           func() error { return mgr.SyncCookie(c.Context, s) },
		}
		w.onFail = func(err error) {
			writeSessionUnavailable(c, w, err)
		}
		c.Writer = w
		c.Next()
		if err := mgr.Save(c.Context, s); err != nil {
			logger.WithContext(c.Request.Context()).Error("session save failed", zap.Error(err))
			if !w.failed && !w.Written() {
				w.fail(err)
			}
		}
	}
}

func failSessionUnavailable(c *router.Context, err error) {
	logger.WithContext(c.Request.Context()).Error("session store unavailable", zap.Error(err))
	e := *axhttp.ErrInternal
	e.HTTP = nethttp.StatusServiceUnavailable
	e.Message = "session store unavailable"
	e.Err = err
	c.Fail(&e)
	c.Abort()
}

func writeSessionUnavailable(c *router.Context, w *sessionResponseWriter, err error) {
	// Write the fail-closed response through the underlying writer so the
	// session response writer cannot re-enter its hook/error path.
	orig := c.Writer
	c.Writer = w.ResponseWriter
	failSessionUnavailable(c, err)
	c.Writer = orig
}

// sessionResponseWriter runs a one-time persist/validate hook before the first
// response write or flush. The hook returns an error when the store is
// unavailable; in that case the handler response is suppressed and a 503 is
// written instead, and no session cookie is emitted.
type sessionResponseWriter struct {
	gin.ResponseWriter
	once   sync.Once
	sync   func() error
	onFail func(error)
	failed bool
}

func (w *sessionResponseWriter) runSync() bool {
	if w.failed {
		return false
	}
	if w.sync != nil {
		w.once.Do(func() {
			if err := w.sync(); err != nil {
				w.failed = true
				if w.onFail != nil {
					w.onFail(err)
				}
			}
		})
	}
	return !w.failed
}

func (w *sessionResponseWriter) fail(err error) {
	if w.failed {
		return
	}
	w.failed = true
	if w.onFail != nil {
		w.onFail(err)
	}
}

func (w *sessionResponseWriter) WriteHeader(code int) {
	if !w.runSync() {
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *sessionResponseWriter) WriteHeaderNow() {
	if !w.runSync() {
		return
	}
	w.ResponseWriter.WriteHeaderNow()
}

func (w *sessionResponseWriter) Write(b []byte) (int, error) {
	if !w.runSync() {
		return 0, nil
	}
	return w.ResponseWriter.Write(b)
}

func (w *sessionResponseWriter) WriteString(s string) (int, error) {
	if !w.runSync() {
		return 0, nil
	}
	return w.ResponseWriter.WriteString(s)
}

func (w *sessionResponseWriter) Flush() {
	if !w.runSync() {
		return
	}
	w.ResponseWriter.Flush()
}
