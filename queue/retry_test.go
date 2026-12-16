package queue

import (
	"context"
	"errors"
	"testing"
)

func TestProcess(t *testing.T) {
	ctx := context.Background()

	// ack
	if o, err := Process(ctx, &Message{Attempts: 0}, func(context.Context, *Message) error { return nil }, 3); o != Ack || err != nil {
		t.Fatalf("ack = %v,%v", o, err)
	}

	// retry (under budget)
	if o, _ := Process(ctx, &Message{Attempts: 0}, func(context.Context, *Message) error { return errors.New("x") }, 3); o != Retry {
		t.Fatalf("retry = %v", o)
	}

	// dead letter (at budget)
	if o, _ := Process(ctx, &Message{Attempts: 3}, func(context.Context, *Message) error { return errors.New("x") }, 3); o != DeadLetter {
		t.Fatalf("dlq = %v", o)
	}

	// panic becomes an error and follows the retry path
	o, err := Process(ctx, &Message{Attempts: 0}, func(context.Context, *Message) error { panic("boom") }, 3)
	if o != Retry || err == nil {
		t.Fatalf("panic = %v, %v; want Retry + non-nil error", o, err)
	}
}
