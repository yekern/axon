package websocket

import (
	"context"
	"testing"
	"time"

	"github.com/yekern/axon/config"
)

type blockingBus struct {
	closeBlock chan struct{}
}

func (b *blockingBus) Publish(ctx context.Context, _ Message) error {
	<-ctx.Done()
	return ctx.Err()
}

func (b *blockingBus) Subscribe(func(Message)) error { return nil }

func (b *blockingBus) Close() error {
	if b.closeBlock != nil {
		<-b.closeBlock
	}
	return nil
}

func TestBusPublishAndCloseAreBounded(t *testing.T) {
	release := make(chan struct{})
	m := NewManager(config.WSConfig{}, &blockingBus{closeBlock: release})
	m.busPublishTimeout = 25 * time.Millisecond

	start := time.Now()
	m.Broadcast([]byte("x"))
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Broadcast with blocked bus took %v, want bounded", elapsed)
	}

	closed := make(chan struct{})
	go func() {
		m.CloseWithTimeout(25 * time.Millisecond)
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("CloseWithTimeout blocked on slow bus")
	}
	close(release)
}

func TestRegisterAfterCloseRejected(t *testing.T) {
	m := NewManager(config.WSConfig{}, nil)
	m.Close()
	c := &Connection{send: make(chan []byte, 1)}
	if m.register(c) {
		t.Fatal("register after Close should return false")
	}
	if m.ConnCount() != 0 {
		t.Fatalf("ConnCount after closed register = %d", m.ConnCount())
	}
}
