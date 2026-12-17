package queue

import (
	"context"
	"fmt"
	"runtime/debug"

	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
)

// Outcome classifies the result of processing one message, so a driver knows
// whether to ack, requeue, or dead-letter it.
type Outcome int

const (
	// Ack means the handler succeeded; remove the message.
	Ack Outcome = iota
	// Retry means the handler failed and the retry budget remains; requeue.
	Retry
	// DeadLetter means the handler failed past retry_max; move to the DLQ.
	DeadLetter
)

// Process invokes handler with panic recovery and classifies the result per
// the retry policy: nil → Ack; error with Attempts+1 < retryMax → Retry; error
// at/after retryMax → DeadLetter. retryMax <= 0 means no retry budget (first
// failure is dead-lettered immediately). A handler panic is converted to an
// error and follows the same retry/dead-letter path, with the stack recorded,
// so it never crashes the consuming goroutine (queue.md §2).
func Process(ctx context.Context, msg *Message, handler Handler, retryMax int) (outcome Outcome, err error) {
	exhausted := func() bool {
		return retryMax <= 0 || msg.Attempts+1 >= retryMax
	}
	defer func() {
		if r := recover(); r != nil {
			stack := debug.Stack()
			logger.WithContext(ctx).Error("queue: handler panic",
				zap.Any("panic", r), zap.ByteString("stack", stack))
			err = fmt.Errorf("queue: handler panic: %v\n%s", r, stack)
			// A panic is a failure: classify it the same as a handler error.
			if exhausted() {
				outcome = DeadLetter
			} else {
				outcome = Retry
			}
		}
	}()

	err = handler(ctx, msg)
	if err == nil {
		return Ack, nil
	}
	if exhausted() {
		return DeadLetter, err
	}
	return Retry, err
}
