package event

import (
	"context"
	"strings"
	"testing"

	"github.com/yekern/axon/queue"
)

type captureQueue struct {
	ids []string
}

func (q *captureQueue) Publish(_ context.Context, _ string, msg *queue.Message, _ ...queue.PublishOption) error {
	q.ids = append(q.ids, msg.ID)
	return nil
}
func (q *captureQueue) Consume(context.Context, string, string, queue.Handler, ...queue.ConsumeOption) error {
	return nil
}
func (q *captureQueue) Close() error { return nil }

func TestEmitQueueNilAndUniqueIDs(t *testing.T) {
	d := NewDispatcher(WithQueue(&captureQueue{}, "t"))
	if err := d.EmitQueue(context.Background(), nil); err == nil {
		t.Fatal("EmitQueue(nil) should error")
	}

	cq := &captureQueue{}
	d2 := NewDispatcher(WithQueue(cq, "t"))
	for i := 0; i < 2; i++ {
		if err := d2.EmitQueue(context.Background(), &userCreated{UserID: 42}); err != nil {
			t.Fatal(err)
		}
	}
	if len(cq.ids) != 2 || cq.ids[0] == "" || cq.ids[0] == cq.ids[1] {
		t.Fatalf("emitted IDs = %v, want two distinct non-empty IDs", cq.ids)
	}
}

func TestEmitAsyncNilDoesNotPanic(t *testing.T) {
	var got error
	d := NewDispatcher(WithPoolSize(1), WithErrorHandler(func(err error) { got = err }))
	defer d.Close()
	d.EmitAsync(context.Background(), nil)
	if got == nil || !strings.Contains(got.Error(), "nil event") {
		t.Fatalf("EmitAsync(nil) error = %v, want nil event", got)
	}
}
