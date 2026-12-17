package websocket

import (
	"testing"

	"github.com/yekern/axon/config"
)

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
