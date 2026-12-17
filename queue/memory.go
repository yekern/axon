package queue

import (
	"context"
	"errors"
	"sync"
	"time"
)

// memoryQueue is an in-process Queue used when a cloud/standalone driver is
// configured without an instance (empty endpoint/url/nsqd) — the "no instance"
// mock of queue.md T14, mirroring the storage "no AK" mock. It exercises the
// same Publish/Consume/retry/dead-letter contract over channels.
type memoryQueue struct {
	mu       sync.Mutex
	subs     map[string][]chan *Message
	retryMax int
}

func newMemoryQueue(retryMax int) *memoryQueue {
	return &memoryQueue{
		subs:     make(map[string][]chan *Message),
		retryMax: retryMax,
	}
}

func (m *memoryQueue) Publish(ctx context.Context, topic string, msg *Message, opts ...PublishOption) error {
	if msg == nil {
		return errors.New("queue: memory publish with nil message")
	}
	o := resolvePublishOptions(opts)
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}
	if o.Delay > 0 {
		clone := *msg
		time.AfterFunc(o.Delay, func() { m.deliver(topic, &clone) })
		return nil
	}
	m.deliver(topic, msg)
	return nil
}

func (m *memoryQueue) deliver(topic string, msg *Message) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ch := range m.subs[topic] {
		select {
		case ch <- cloneMessage(msg):
		default: // drop for slow consumers (at-least-once is the real drivers' job)
		}
	}
}

// cloneMessage copies a Message (and its mutable slices/maps) so concurrent
// subscribers never share state on retry/attempt increments.
func cloneMessage(msg *Message) *Message {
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

func (m *memoryQueue) Consume(ctx context.Context, topic, group string, handler Handler, opts ...ConsumeOption) error {
	o := resolveConsumeOptions(opts)
	if o.Concurrency < 1 {
		o.Concurrency = 1
	}
	ch := make(chan *Message, 64)
	m.mu.Lock()
	m.subs[topic] = append(m.subs[topic], ch)
	m.mu.Unlock()
	defer m.unsubscribe(topic, ch)

	var wg sync.WaitGroup
	for i := 0; i < o.Concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.consumeLoop(ctx, topic, ch, handler)
		}()
	}

	<-ctx.Done()
	wg.Wait()
	return ctx.Err()
}

func (m *memoryQueue) consumeLoop(ctx context.Context, topic string, ch chan *Message, handler Handler) {
	// Retries are kept in a local pending queue instead of being re-sent to the
	// bounded channel, where a full buffer would silently drop them.
	var pending []*Message
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		var msg *Message
		if len(pending) > 0 {
			// Give cancellation a chance before every retry and apply a small
			// backoff so a failing handler cannot spin the CPU.
			delay := 10 * time.Millisecond
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			msg = pending[0]
			pending = pending[1:]
		} else {
			select {
			case <-ctx.Done():
				return
			case msg = <-ch:
			}
		}
		if msg == nil {
			continue
		}
		outcome, _ := Process(ctx, msg, handler, m.retryMax)
		switch outcome {
		case Ack:
			// delivered once
		case Retry:
			msg.Attempts++
			pending = append(pending, cloneMessage(msg))
		case DeadLetter:
			m.deliver(topic+".dlq", msg)
		}
	}
}

func (m *memoryQueue) unsubscribe(topic string, ch chan *Message) {
	m.mu.Lock()
	defer m.mu.Unlock()
	subs := m.subs[topic]
	for i, s := range subs {
		if s == ch {
			m.subs[topic] = append(subs[:i], subs[i+1:]...)
			break
		}
	}
}

func (m *memoryQueue) Close() error { return nil }

// Probe always succeeds (in-process mock).
func (m *memoryQueue) Probe(context.Context) error { return nil }
