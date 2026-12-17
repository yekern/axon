package axon

import "github.com/yekern/axon/cookie"

// Cookie returns the assembled cookie manager, or nil before bootstrap.
func (a *Application) Cookie() *cookie.Manager { return a.cookie }

// SetCookie stores the assembled cookie manager.
func (a *Application) SetCookie(c *cookie.Manager) error {
	return a.setNonCoreDependency("cookie", func() { a.cookie = c })
}
