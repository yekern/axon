// Package drivers contains optional external queue driver implementations
// (RocketMQ, RabbitMQ, NSQ). Driver files are isolated by fine-grained build
// tags; they depend only on queue/contract and queue/internal/retry, never the
// public queue facade.
package drivers

import (
	"context"
	"time"

	"github.com/yekern/axon/queue/contract"
	"github.com/yekern/axon/queue/internal/retry"
)

type (
	Queue          = contract.Queue
	Prober         = contract.Prober
	Message        = contract.Message
	Handler        = contract.Handler
	PublishOption  = contract.PublishOption
	ConsumeOption  = contract.ConsumeOption
	Outcome        = contract.Outcome
	PublishOptions = contract.PublishOptions
	ConsumeOptions = contract.ConsumeOptions
)

var (
	ErrUnsupported     = contract.ErrUnsupported
	ErrProbeUnverified = contract.ErrProbeUnverified
	ErrNoInstance      = contract.ErrNoInstance
)

const (
	Ack                     = contract.Ack
	Retry                   = contract.Retry
	DeadLetter              = contract.DeadLetter
	RocketMQProbeUnverified = contract.RocketMQProbeUnverified
	RocketMQProbeNameserver = contract.RocketMQProbeNameserver
)

func Process(ctx context.Context, msg *Message, handler Handler, retryMax int) (Outcome, error) {
	return retry.Process(ctx, msg, handler, retryMax)
}

func resolvePublishOptions(opts []PublishOption) PublishOptions {
	return retry.ResolvePublishOptions(opts)
}

func resolveConsumeOptions(opts []ConsumeOption) ConsumeOptions {
	return retry.ResolveConsumeOptions(opts)
}

func cloneMessage(msg *Message) *Message { return retry.CloneMessage(msg) }

func validateRocketMQProbeMode(mode string) error {
	return contract.ValidateRocketMQProbeMode(mode)
}

func normalizeRocketMQProbeMode(mode string) string {
	return contract.NormalizeRocketMQProbeMode(mode)
}

func WithDelay(d time.Duration) PublishOption { return contract.WithDelay(d) }
func WithTag(tag string) PublishOption        { return contract.WithTag(tag) }
func WithRoutingKey(k string) PublishOption   { return contract.WithRoutingKey(k) }
func WithConcurrency(n int) ConsumeOption     { return contract.WithConcurrency(n) }
