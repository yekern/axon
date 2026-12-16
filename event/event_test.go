package event

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/queue"
)

type testEvent struct{ name string }

func (e *testEvent) Name() string { return e.name }

type userCreated struct {
	UserID int `json:"user_id"`
}

func (e *userCreated) Name() string { return "user.created" }

func mockBridge(t *testing.T) queue.Queue {
	t.Helper()
	q, err := queue.New(config.QueueConfig{Driver: "nsq", RetryMax: 3}, nil)
	if err != nil {
		t.Fatalf("mock queue: %v", err)
	}
	return q
}

func TestEmit(t *testing.T) {
	d := NewDispatcher()
	var order []string
	d.On("user.created", func(context.Context, Event) error { order = append(order, "a"); return nil })
	d.On("user.created", func(context.Context, Event) error { order = append(order, "b"); return nil })

	if err := d.Emit(context.Background(), &testEvent{name: "user.created"}); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	if len(order) != 2 || order[0] != "a" || order[1] != "b" {
		t.Fatalf("order = %v, want [a b] (registration order)", order)
	}
}

func TestEmitAsync(t *testing.T) {
	d := NewDispatcher(WithPoolSize(2))
	done := make(chan struct{})
	d.On("x", func(context.Context, Event) error { close(done); return nil })
	d.EmitAsync(context.Background(), &testEvent{name: "x"})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("async handler not run")
	}
}

func TestDispatcherClose(t *testing.T) {
	d := NewDispatcher(WithPoolSize(2))
	var n atomic.Int32
	d.On("x", func(context.Context, Event) error { n.Add(1); return nil })
	for i := 0; i < 4; i++ {
		d.EmitAsync(context.Background(), &testEvent{name: "x"})
	}
	d.Close() // drains buffered async jobs before returning
	if n.Load() != 4 {
		t.Fatalf("drained %d jobs, want 4", n.Load())
	}
	// Submit after Close is a no-op, not a panic on a closed channel
	d.EmitAsync(context.Background(), &testEvent{name: "x"})
	if n.Load() != 4 {
		t.Fatalf("post-close emit ran, want no-op")
	}
}

func TestPanicRecover(t *testing.T) {
	d := NewDispatcher()
	d.On("x", func(context.Context, Event) error { panic("boom") })
	err := d.Emit(context.Background(), &testEvent{name: "x"})
	if err == nil {
		t.Fatal("panic should become an error")
	}
	// the process must not have died: a second emit still works
	if err := d.Emit(context.Background(), &testEvent{name: "y"}); err != nil {
		t.Fatalf("after panic: %v", err)
	}
}

func TestQueueBridge(t *testing.T) {
	d := NewDispatcher(WithQueue(mockBridge(t), "app.events"))
	d.Register("user.created", func() Event { return &userCreated{} })

	received := make(chan Event, 1)
	d.On("user.created", func(_ context.Context, e Event) error {
		received <- e
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.Consume(ctx, "g")
	time.Sleep(50 * time.Millisecond) // let the consumer subscribe

	if err := d.EmitQueue(ctx, &userCreated{UserID: 42}); err != nil {
		t.Fatalf("EmitQueue: %v", err)
	}
	select {
	case e := <-received:
		uc, ok := e.(*userCreated)
		if !ok || uc.UserID != 42 {
			t.Fatalf("got %+v, want *userCreated{42}", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("bridged event not delivered")
	}
}

func TestRegistry(t *testing.T) {
	d := NewDispatcher()
	d.Register("user.created", func() Event { return &userCreated{} })
	if _, ok := d.lookup("user.created"); !ok {
		t.Fatal("registered type not found")
	}
	if _, ok := d.lookup("nope"); ok {
		t.Fatal("unregistered type unexpectedly found")
	}
}

func TestUnknownType(t *testing.T) {
	q := mockBridge(t)
	d := NewDispatcher(WithQueue(q, "app.events"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dlq := make(chan *queue.Message, 8)
	go q.Consume(ctx, "app.events.dlq", "g", func(_ context.Context, m *queue.Message) error {
		dlq <- m
		return nil
	})
	go d.Consume(ctx, "g")
	time.Sleep(50 * time.Millisecond)

	body, _ := json.Marshal(envelope{Type: "unknown.type", Payload: json.RawMessage(`{}`)})
	if err := q.Publish(ctx, "app.events", &queue.Message{Body: body}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	select {
	case m := <-dlq:
		var env envelope
		if err := json.Unmarshal(m.Body, &env); err != nil || env.Type != "unknown.type" {
			t.Fatalf("dlq body = %s, err = %v", m.Body, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("unknown type not dead-lettered")
	}
}
