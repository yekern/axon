package event

import (
	"context"
	"encoding/json"
	"runtime"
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

type eventCaptureQueue struct {
	published chan *queue.Message
	handlers  chan queue.Handler
}

func (q *eventCaptureQueue) Publish(_ context.Context, _ string, msg *queue.Message, _ ...queue.PublishOption) error {
	cp := *msg
	if msg.Headers != nil {
		cp.Headers = make(map[string]string, len(msg.Headers))
		for k, v := range msg.Headers {
			cp.Headers[k] = v
		}
	}
	q.published <- &cp
	return nil
}

func (q *eventCaptureQueue) Consume(ctx context.Context, _, _ string, h queue.Handler, _ ...queue.ConsumeOption) error {
	q.handlers <- h
	<-ctx.Done()
	return ctx.Err()
}

func (q *eventCaptureQueue) Close() error { return nil }

func TestQueueBridgePreservesMessageMetadata(t *testing.T) {
	q := &eventCaptureQueue{
		published: make(chan *queue.Message, 1),
		handlers:  make(chan queue.Handler, 1),
	}
	d := NewDispatcher(WithQueue(q, "app.events"))
	d.Register("user.created", func() Event { return &userCreated{} })
	metas := make(chan Delivery, 2)
	events := make(chan Event, 2)
	d.On("user.created", func(ctx context.Context, e Event) error {
		meta, ok := DeliveryFromContext(ctx)
		if !ok {
			t.Error("DeliveryFromContext missing")
		}
		metas <- meta
		events <- e
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = d.Consume(ctx, "g")
		close(done)
	}()
	var handler queue.Handler
	select {
	case handler = <-q.handlers:
	case <-time.After(time.Second):
		t.Fatal("consume handler not registered")
	}
	if err := d.EmitQueue(context.Background(), &userCreated{UserID: 7}); err != nil {
		t.Fatalf("EmitQueue: %v", err)
	}
	var msg *queue.Message
	select {
	case msg = <-q.published:
	case <-time.After(time.Second):
		t.Fatal("EmitQueue did not publish")
	}
	if msg.ID == "" {
		t.Fatal("published message ID is empty")
	}
	var raw map[string]any
	if err := json.Unmarshal(msg.Body, &raw); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if raw["id"] != msg.ID || raw["type"] != "user.created" {
		t.Fatalf("envelope metadata = %v, want id=%q type=user.created", raw, msg.ID)
	}
	if _, ok := raw["timestamp"]; !ok {
		t.Fatalf("envelope missing timestamp: %v", raw)
	}

	delivered := *msg
	delivered.Headers = map[string]string{"trace_id": "abc", "axon:notified": "mail"}
	delivered.Attempts = 2
	if err := handler(context.Background(), &delivered); err != nil {
		t.Fatalf("handler redelivery: %v", err)
	}
	meta := <-metas
	ev := <-events
	uc, ok := ev.(*userCreated)
	if !ok || uc.UserID != 7 {
		t.Fatalf("event = %#v, want UserID 7", ev)
	}
	if meta.ID != msg.ID || meta.EnvelopeID != msg.ID || meta.Attempts != 2 {
		t.Fatalf("delivery meta = %+v, want id=%q attempts=2", meta, msg.ID)
	}
	if meta.Timestamp.IsZero() || meta.Headers["trace_id"] != "abc" || meta.Headers["axon:notified"] != "mail" {
		t.Fatalf("delivery metadata lost: %+v", meta)
	}

	// A broker that drops Message.ID still leaves the envelope ID available.
	noID := *msg
	noID.ID = ""
	noID.Headers = map[string]string{"k": "v"}
	if err := handler(context.Background(), &noID); err != nil {
		t.Fatalf("handler without broker ID: %v", err)
	}
	meta2 := <-metas
	<-events
	if meta2.ID != msg.ID || meta2.EnvelopeID != msg.ID || meta2.Headers["k"] != "v" {
		t.Fatalf("fallback delivery meta = %+v", meta2)
	}
	cancel()
	<-done
}

func waitGoroutinesAtMost(t *testing.T, max int, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= max {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return runtime.NumGoroutine() <= max
}

func TestWorkerPoolCloseDrainsBufferedJobs(t *testing.T) {
	p := newWorkerPool(2)
	var ran atomic.Int32
	for range 6 {
		if !p.Submit(func() {
			time.Sleep(5 * time.Millisecond)
			ran.Add(1)
		}) {
			t.Fatal("Submit failed")
		}
	}
	start := time.Now()
	p.Close()
	if ran.Load() != 6 {
		t.Fatalf("Close returned before buffered jobs drained: ran=%d, want 6", ran.Load())
	}
	if elapsed := time.Since(start); elapsed >= poolCloseTimeout {
		t.Fatalf("cooperative Close took %v, want under %v", elapsed, poolCloseTimeout)
	}
	if got := p.pending.Load(); got != 0 {
		t.Fatalf("pending jobs after cooperative Close = %d, want 0", got)
	}
}

func TestWorkerPoolLazyIdleAndNoLeak(t *testing.T) {
	runtime.GC()
	baseline := runtime.NumGoroutine()
	p := newWorkerPool(100)
	time.Sleep(25 * time.Millisecond)
	if got := runtime.NumGoroutine(); got > baseline+2 {
		t.Fatalf("newWorkerPool eagerly spawned goroutines: baseline=%d now=%d", baseline, got)
	}
	var ran atomic.Int32
	for i := 0; i < 8; i++ {
		if !p.Submit(func() { ran.Add(1) }) {
			t.Fatal("Submit failed")
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for ran.Load() != 8 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if ran.Load() != 8 {
		t.Fatalf("ran = %d, want 8", ran.Load())
	}
	if !waitGoroutinesAtMost(t, baseline+2, 2*time.Second) {
		t.Fatalf("idle workers did not exit: baseline=%d now=%d", baseline, runtime.NumGoroutine())
	}
	p.Close()
	if p.Submit(func() {}) {
		t.Fatal("Submit after Close accepted a job")
	}
	if !waitGoroutinesAtMost(t, baseline+2, time.Second) {
		t.Fatalf("worker goroutines leaked after Close: baseline=%d now=%d", baseline, runtime.NumGoroutine())
	}
}

func TestWorkerPoolLazyPeakConcurrencyBounded(t *testing.T) {
	p := newWorkerPool(4)
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	var current, peak, done atomic.Int32
	for i := 0; i < 4; i++ {
		if !p.Submit(func() {
			n := current.Add(1)
			for {
				old := peak.Load()
				if n <= old || peak.CompareAndSwap(old, n) {
					break
				}
			}
			started <- struct{}{}
			<-release
			current.Add(-1)
			done.Add(1)
		}) {
			t.Fatal("Submit failed")
		}
	}
	for i := 0; i < 4; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d workers started concurrently", i)
		}
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for done.Load() != 4 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	p.Close()
	if done.Load() != 4 {
		t.Fatalf("completed = %d, want 4", done.Load())
	}
	if peak.Load() != 4 {
		t.Fatalf("peak concurrency = %d, want 4", peak.Load())
	}
}
