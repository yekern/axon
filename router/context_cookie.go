package router

import (
	"github.com/yekern/axon/cookie"
	"github.com/yekern/axon/support"
)

// Cookies returns the request-scoped cookie manager injected by bootstrap, or
// nil when no cookie manager is installed. Pass c.Context when calling manager
// methods: c.Cookies().Set(c.Context, "name", "value", cookie.WithMaxAge(60)).
func (c *Context) Cookies() *cookie.Manager {
	v, ok := c.Get(string(support.CookieKey))
	if !ok {
		return nil
	}
	mgr, ok := v.(*cookie.Manager)
	if !ok || mgr == nil {
		return nil
	}
	return mgr
}
