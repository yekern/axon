package axon

import "github.com/yekern/axon/queue"

// Queue returns the message queue, or nil before bootstrap.
func (a *Application) Queue() queue.Queue { return a.queue }

// SetQueue stores the assembled queue backend.
func (a *Application) SetQueue(q queue.Queue) error {
	return a.setNonCoreDependency("queue", func() { a.queue = q })
}
