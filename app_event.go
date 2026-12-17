package axon

import "github.com/yekern/axon/event"

// EventDispatcher returns the in-process event dispatcher, or nil before
// bootstrap.
func (a *Application) EventDispatcher() *event.Dispatcher { return a.events }

// SetEventDispatcher stores the assembled dispatcher.
func (a *Application) SetEventDispatcher(d *event.Dispatcher) error {
	return a.setNonCoreDependency("event dispatcher", func() { a.events = d })
}
