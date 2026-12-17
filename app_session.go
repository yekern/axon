package axon

import "github.com/yekern/axon/session"

// Session returns the session manager, or nil before bootstrap.
func (a *Application) Session() *session.Manager { return a.session }

// SetSession stores the assembled session manager.
func (a *Application) SetSession(m *session.Manager) error {
	return a.setNonCoreDependency("session", func() { a.session = m })
}
