package queue

import (
	"context"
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
		case ch <- msg:
		default: // drop for slow consumers (at-least-once is the real drivers' job)
		}
	}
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

	for i := 0; i < o.Concurrency; i++ {
		go m.consumeLoop(ctx, topic, ch, handler)
	}

	<-ctx.Done()
	return ctx.Err()
}

func (m *memoryQueue) consumeLoop(ctx context.Context, topic string, ch <-chan *Message, handler Handler) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-ch:
			outcome, _ := Process(ctx, msg, handler, m.retryMax)
			switch outcome {
			case Ack:
				// delivered once
			case Retry:
				msg.Attempts++
				m.deliver(topic, msg)
			case DeadLetter:
				m.deliver(topic+".dlq", msg)
			}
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
