package axon

import "github.com/yekern/axon/notification"

// Notifier returns the notification orchestrator, or nil before bootstrap.
func (a *Application) Notifier() *notification.Notifier { return a.notifier }

// SetNotifier stores the assembled notification orchestrator.
func (a *Application) SetNotifier(n *notification.Notifier) error {
	return a.setNonCoreDependency("notifier", func() { a.notifier = n })
}
