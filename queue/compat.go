package queue

import "github.com/yekern/axon/queue/internal/retry"

// Thin compatibility wrappers for in-package drivers/tests; implementation
// lives in queue/internal/retry.
func resolvePublishOptions(opts []PublishOption) PublishOptions {
	return retry.ResolvePublishOptions(opts)
}

func resolveConsumeOptions(opts []ConsumeOption) ConsumeOptions {
	return retry.ResolveConsumeOptions(opts)
}

func cloneMessage(msg *Message) *Message {
	return retry.CloneMessage(msg)
}
