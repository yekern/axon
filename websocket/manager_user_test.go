package websocket

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/support"
)

type recordingBus struct {
	mu        sync.Mutex
	published []Message
}

func (b *recordingBus) Publish(_ context.Context, msg Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.published = append(b.published, msg)
	return nil
}

func (b *recordingBus) Subscribe(func(Message)) error { return nil }

func (b *recordingBus) Close() error { return nil }

func TestSendToUser(t *testing.T) {
	bus := &recordingBus{}
	m := NewManager(config.WSConfig{}, bus)
	u1a := &Connection{send: make(chan []byte, 1), id: &support.Identity{UserID: "u1"}}
	u1b := &Connection{send: make(chan []byte, 1), id: &support.Identity{UserID: "u1"}}
	u2 := &Connection{send: make(chan []byte, 1), id: &support.Identity{UserID: "u2"}}
	anon := &Connection{send: make(chan []byte, 1)}
	m.register(u1a)
	m.register(u1b)
	m.register(u2)
	m.register(anon)

	m.SendToUser("u1", []byte("hello"))
	for name, c := range map[string]*Connection{"u1a": u1a, "u1b": u1b} {
		select {
		case got := <-c.send:
			if string(got) != "hello" {
				t.Fatalf("%s got %q", name, got)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s did not receive user message", name)
		}
	}
	select {
	case got := <-u2.send:
		t.Fatalf("u2 received %q", got)
	default:
	}
	select {
	case got := <-anon.send:
		t.Fatalf("anonymous received %q", got)
	default:
	}

	// Cross-instance publish: SendToUser publishes a user-targeted message
	// tagged with this instance's origin.
	bus.mu.Lock()
	if len(bus.published) != 1 {
		bus.mu.Unlock()
		t.Fatalf("published %d messages, want 1", len(bus.published))
	}
	pub := bus.published[0]
	bus.mu.Unlock()
	if pub.User != "u1" || pub.Room != "" || string(pub.Data) != "hello" || pub.Origin != m.instanceID {
		t.Fatalf("published message = %+v", pub)
	}
	raw, err := json.Marshal(pub)
	if err != nil {
		t.Fatalf("marshal bus message: %v", err)
	}
	var decoded Message
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal bus message: %v", err)
	}
	if decoded.User != "u1" || decoded.Room != "" || string(decoded.Data) != "hello" {
		t.Fatalf("JSON round-trip = %+v", decoded)
	}

	// Self-echo from this instance is skipped (local delivery already happened).
	m.handleBusMessage(Message{User: "u1", Origin: m.instanceID, Data: []byte("echo")})
	for name, c := range map[string]*Connection{"u1a": u1a, "u1b": u1b} {
		select {
		case got := <-c.send:
			t.Fatalf("%s received self-echo %q", name, got)
		default:
		}
	}

	// Remote bus delivery (handleBusMessage) routes by user to every connection.
	m.handleBusMessage(Message{User: "u1", Origin: "other-instance", Data: []byte("remote")})
	for name, c := range map[string]*Connection{"u1a": u1a, "u1b": u1b} {
		select {
		case got := <-c.send:
			if string(got) != "remote" {
				t.Fatalf("%s got %q", name, got)
			}
		default:
			t.Fatalf("%s did not receive remote user message", name)
		}
	}

	// Empty user id is a no-op.
	m.SendToUser("", []byte("nobody"))
	select {
	case got := <-u1a.send:
		t.Fatalf("u1a received %q for empty user", got)
	default:
	}
}
