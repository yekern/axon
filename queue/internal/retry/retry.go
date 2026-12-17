// Package retry owns queue message processing outcomes, publish/consume option
// resolution and message cloning helpers. It must not import public queue.
package retry

import (
	"context"
	"fmt"
	"runtime/debug"

	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/queue/contract"
)

// Process invokes handler with panic recovery and classifies the result per
// the retry policy: nil → Ack; error with Attempts+1 < retryMax → Retry; error
// at/after retryMax → DeadLetter. retryMax <= 0 means no retry budget.
func Process(ctx context.Context, msg *contract.Message, handler contract.Handler, retryMax int) (outcome contract.Outcome, err error) {
	exhausted := func() bool {
		return retryMax <= 0 || msg.Attempts+1 >= retryMax
	}
	defer func() {
		if r := recover(); r != nil {
			stack := debug.Stack()
			logger.WithContext(ctx).Error("queue: handler panic",
				zap.Any("panic", r), zap.ByteString("stack", stack))
			err = fmt.Errorf("queue: handler panic: %v\n%s", r, stack)
			if exhausted() {
				outcome = contract.DeadLetter
			} else {
				outcome = contract.Retry
			}
		}
	}()
	err = handler(ctx, msg)
	if err == nil {
		return contract.Ack, nil
	}
	if exhausted() {
		return contract.DeadLetter, err
	}
	return contract.Retry, err
}

// ResolvePublishOptions applies functional publish options.
func ResolvePublishOptions(opts []contract.PublishOption) contract.PublishOptions {
	var o contract.PublishOptions
	for _, apply := range opts {
		if apply != nil {
			apply(&o)
		}
	}
	return o
}

// ResolveConsumeOptions applies functional consume options.
func ResolveConsumeOptions(opts []contract.ConsumeOption) contract.ConsumeOptions {
	var o contract.ConsumeOptions
	for _, apply := range opts {
		if apply != nil {
			apply(&o)
		}
	}
	return o
}

// CloneMessage copies a Message and its mutable slices/maps.
func CloneMessage(msg *contract.Message) *contract.Message {
	if msg == nil {
		return nil
	}
	cp := *msg
	if msg.Body != nil {
		cp.Body = append([]byte(nil), msg.Body...)
	}
	if msg.Headers != nil {
		cp.Headers = make(map[string]string, len(msg.Headers))
		for k, v := range msg.Headers {
			cp.Headers[k] = v
		}
	}
	return &cp
}
