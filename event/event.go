// Package event provides an in-process event dispatcher with a bounded worker
// pool, panic recovery, and an optional queue bridge for cross-process events
// — event.md.
package event

import "context"

// Event is anything dispatched by name. Name also keys the JSON `type` field
// when bridged over a queue.
type Event interface {
	Name() string
}

// Handler processes one event; a non-nil error is the first error returned by
// Emit (synchronous) or logged by EmitAsync.
type Handler func(ctx context.Context, e Event) error

// Middleware wraps a handler (e.g. recovery, logging).
type Middleware func(next Handler) Handler
