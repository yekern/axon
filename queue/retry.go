package queue

import (
	"context"

	"github.com/yekern/axon/queue/contract"
	"github.com/yekern/axon/queue/internal/retry"
)

// Outcome classifies the result of processing one message.
type Outcome = contract.Outcome

const (
	Ack        = contract.Ack
	Retry      = contract.Retry
	DeadLetter = contract.DeadLetter
)

// Process invokes handler with panic recovery and classifies the result per
// the retry policy (see internal/retry).
func Process(ctx context.Context, msg *Message, handler Handler, retryMax int) (Outcome, error) {
	return retry.Process(ctx, msg, handler, retryMax)
}
