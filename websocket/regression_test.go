package websocket

import (
	"testing"

	"github.com/yekern/axon/config"
)

func TestSendToEmptyRoomDoesNotBroadcast(t *testing.T) {
	m := NewManager(config.WSConfig{}, nil)
	c := &Connection{send: make(chan []byte, 1)}
	m.register(c)
	m.SendToRoom("", []byte("leak"))
	select {
	case got := <-c.send:
		t.Fatalf("SendToRoom(\"\") broadcast %q to all connections", got)
	default:
	}
}
