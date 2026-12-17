// Package queue provides a lightweight queue abstraction with unified retry
// and dead-letter semantics over pluggable backends (Redis Streams first, then
// RocketMQ/RabbitMQ/NSQ) — queue.md.
package queue

import (
	"context"
	"errors"
	"time"
)

// ErrUnsupported is returned when a driver cannot perform an optional
// operation (e.g. WithDelay on NSQ).
var ErrUnsupported = errors.New("queue: operation not supported by this driver")

// Queue is the common contract every backend implements.
type Queue interface {
	Publish(ctx context.Context, topic string, msg *Message, opts ...PublishOption) error
	Consume(ctx context.Context, topic, group string, handler Handler, opts ...ConsumeOption) error
	Close() error
}

// Prober is the optional readiness capability: /readyz reports an error from
// Probe as a failed "queue" check.
type Prober interface {
	Probe(ctx context.Context) error
}

// Message is a queue payload. ID supports business-side dedup; Attempts is the
// delivery count, used by the retry/dead-letter policy.
type Message struct {
	ID        string
	Body      []byte
	Headers   map[string]string
	Timestamp time.Time
	Attempts  int
}

// Handler processes one message. Returning nil acknowledges it (removed from
// the queue); returning an error requeues it for retry (at-least-once).
type Handler func(ctx context.Context, msg *Message) error

// PublishOption mutates a publish request. Unknown options are ignored per
// driver.
type PublishOption func(*PublishOptions)

// PublishOptions is the resolved set of publish options.
type PublishOptions struct {
	Delay      time.Duration
	Tag        string // RocketMQ
	RoutingKey string // RabbitMQ
}

// WithDelay schedules delivery after a delay (Redis sorted set, RabbitMQ
// TTL+DLX, RocketMQ delay level; NSQ returns ErrUnsupported).
func WithDelay(d time.Duration) PublishOption {
	return func(o *PublishOptions) { o.Delay = d }
}

// WithTag sets the RocketMQ tag.
func WithTag(tag string) PublishOption {
	return func(o *PublishOptions) { o.Tag = tag }
}

// WithRoutingKey sets the RabbitMQ routing key.
func WithRoutingKey(k string) PublishOption {
	return func(o *PublishOptions) { o.RoutingKey = k }
}

// ConsumeOption mutates a consume request.
type ConsumeOption func(*ConsumeOptions)

// ConsumeOptions is the resolved set of consume options.
type ConsumeOptions struct {
	Concurrency int
}

// WithConcurrency sets the number of concurrent consumers (>=1).
func WithConcurrency(n int) ConsumeOption {
	return func(o *ConsumeOptions) { o.Concurrency = n }
}
