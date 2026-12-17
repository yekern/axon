// Package queue provides a lightweight queue abstraction with unified retry
// and dead-letter semantics over pluggable backends — queue.md.
package queue

import (
	"time"

	"github.com/yekern/axon/queue/contract"
)

// Public contract aliases keep queue.* and contract.* identical types.
var (
	ErrUnsupported     = contract.ErrUnsupported
	ErrProbeUnverified = contract.ErrProbeUnverified
)

type (
	Queue          = contract.Queue
	Prober         = contract.Prober
	Message        = contract.Message
	Handler        = contract.Handler
	PublishOption  = contract.PublishOption
	PublishOptions = contract.PublishOptions
	ConsumeOption  = contract.ConsumeOption
	ConsumeOptions = contract.ConsumeOptions
	Driver         = contract.Driver
	Deps           = contract.Deps
	DepsDriver     = contract.DepsDriver
)

// WithDelay schedules delivery after a delay.
func WithDelay(d time.Duration) PublishOption { return contract.WithDelay(d) }

// WithTag sets the RocketMQ tag.
func WithTag(tag string) PublishOption { return contract.WithTag(tag) }

// WithRoutingKey sets the RabbitMQ routing key.
func WithRoutingKey(k string) PublishOption { return contract.WithRoutingKey(k) }

// WithConcurrency sets the number of concurrent consumers (>=1).
func WithConcurrency(n int) ConsumeOption { return contract.WithConcurrency(n) }
