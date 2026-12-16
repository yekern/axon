package router

import (
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/support"
)

// Session returns the current request's server-side session, or nil when the
// session middleware is not installed. It reads the *session.Manager placed in
// the request KV by middleware.Session and loads/creates the session for the
// request cookie; repeated calls within one request return the same Session.
func (c *Context) Session() *session.Session {
	v, ok := c.Get(string(support.SessionKey))
	if !ok {
		return nil
	}
	mgr, ok := v.(*session.Manager)
	if !ok || mgr == nil {
		return nil
	}
	return mgr.From(c.Context)
}
