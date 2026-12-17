// Package contract is the public leaf contract for queue drivers: shared
// interfaces, message/options/outcome types and driver dependency seams. It
// must not import the public queue facade.
package contract

import (
	"context"
	"errors"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/yekern/axon/config"
)

// ErrUnsupported is returned when a driver cannot perform an optional
// operation (e.g. WithDelay on NSQ).
var ErrUnsupported = errors.New("queue: operation not supported by this driver")

// ErrProbeUnverified is returned by experimental cloud/standalone drivers whose
// SDK exposes no reliable broker health check.
var ErrProbeUnverified = errors.New("queue: experimental driver probe is not verified against a real broker")

// Queue is the common contract every backend implements.
type Queue interface {
	Publish(ctx context.Context, topic string, msg *Message, opts ...PublishOption) error
	Consume(ctx context.Context, topic, group string, handler Handler, opts ...ConsumeOption) error
	Close() error
}

// Prober is the optional readiness capability.
type Prober interface {
	Probe(ctx context.Context) error
}

// Message is a queue payload.
type Message struct {
	ID        string
	Body      []byte
	Headers   map[string]string
	Timestamp time.Time
	Attempts  int
}

// Handler processes one message; nil acknowledges, error requeues.
type Handler func(ctx context.Context, msg *Message) error

// PublishOption mutates a publish request.
type PublishOption func(*PublishOptions)

// PublishOptions is the resolved set of publish options.
type PublishOptions struct {
	Delay      time.Duration
	Tag        string
	RoutingKey string
}

// WithDelay schedules delivery after a delay.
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

// Driver constructs a queue backend from its config.
type Driver interface {
	Name() string
	Open(cfg config.QueueConfig, client *goredis.Client) (Queue, error)
}

// Deps carries optional framework dependencies for drivers.
type Deps struct {
	Redis *goredis.Client
	DB    *gorm.DB
	Env   string
}

// DepsDriver is implemented by drivers that need Deps instead of only Redis.
type DepsDriver interface {
	OpenWithDeps(cfg config.QueueConfig, deps Deps) (Queue, error)
}

// Outcome classifies the result of processing one message.
type Outcome int

const (
	// Ack means the handler succeeded; remove the message.
	Ack Outcome = iota
	// Retry means the handler failed and the retry budget remains; requeue.
	Retry
	// DeadLetter means the handler failed past retry_max; move to the DLQ.
	DeadLetter
)

// ErrNoInstance signals that an optional driver was opened without a broker
// instance; public queue.New maps it to the process-local memory mock.
var ErrNoInstance = errors.New("queue: driver has no configured instance")
