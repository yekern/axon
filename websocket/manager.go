// Package websocket provides long-connection management (hub) with room-based
// broadcast and cross-instance delivery via a redis pub/sub bus (websocket.md).
package websocket

import (
	"context"
	"net/http"
	"sync"
	"time"

	gorilla "github.com/gorilla/websocket"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/support"
)

// Manager is the in-process hub: it tracks connections and rooms and routes
// broadcasts (locally, or through the bus when one is configured).
type Manager struct {
	upgrader  gorilla.Upgrader
	heartbeat time.Duration
	bus       Bus

	mu    sync.RWMutex
	conns map[*Connection]struct{}
	rooms map[string]map[*Connection]struct{}

	closeOnce sync.Once
}

// NewManager builds the hub from WSConfig. bus may be nil (single-instance,
// local delivery only).
func NewManager(cfg config.WSConfig, bus Bus) *Manager {
	heartbeat := time.Duration(cfg.Heartbeat) * time.Second
	if heartbeat <= 0 {
		heartbeat = 30 * time.Second
	}
	handshake := time.Duration(cfg.HandshakeTimeout) * time.Second
	if handshake <= 0 {
		handshake = 10 * time.Second
	}
	m := &Manager{
		heartbeat: heartbeat,
		bus:       bus,
		conns:     make(map[*Connection]struct{}),
		rooms:     make(map[string]map[*Connection]struct{}),
	}
	m.upgrader = gorilla.Upgrader{
		ReadBufferSize:   1024,
		WriteBufferSize:  1024,
		HandshakeTimeout: handshake,
		// Origin is not an auth boundary here — the router's auth middleware
		// validates the token before upgrade (websocket.md §2).
		CheckOrigin: func(*http.Request) bool { return true },
	}
	if bus != nil {
		_ = bus.Subscribe(m.route)
	}
	return m
}

// Upgrade upgrades the HTTP request to a WebSocket connection and registers
// it. The caller runs Run to start the pumps.
func (m *Manager) Upgrade(w http.ResponseWriter, r *http.Request, id *support.Identity) (*Connection, error) {
	wsConn, err := m.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return nil, err
	}
	c := newConnection(wsConn, m, id)
	m.register(c)
	return c, nil
}

// Run starts the connection's read/write pumps and blocks until it closes.
func (m *Manager) Run(c *Connection) { c.run() }

// Join adds c to room.
func (m *Manager) Join(c *Connection, room string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.conns[c]; !ok {
		return // connection already closed/unregistered
	}
	c.join(room)
	if m.rooms[room] == nil {
		m.rooms[room] = make(map[*Connection]struct{})
	}
	m.rooms[room][c] = struct{}{}
}

// Leave removes c from room.
func (m *Manager) Leave(c *Connection, room string) {
	c.leave(room)
	m.mu.Lock()
	if set := m.rooms[room]; set != nil {
		delete(set, c)
		if len(set) == 0 {
			delete(m.rooms, room)
		}
	}
	m.mu.Unlock()
}

// Broadcast sends data to every connection (cross-instance when a bus is set).
func (m *Manager) Broadcast(data []byte) {
	m.deliver(Message{Data: data})
}

// SendToRoom sends data to every connection joined to room.
func (m *Manager) SendToRoom(room string, data []byte) {
	m.deliver(Message{Room: room, Data: data})
}

func (m *Manager) register(c *Connection) {
	m.mu.Lock()
	m.conns[c] = struct{}{}
	m.mu.Unlock()
}

func (m *Manager) unregister(c *Connection) {
	rooms := c.roomsList() // snapshot under c.mu (before taking m.mu)
	m.mu.Lock()
	delete(m.conns, c)
	for _, room := range rooms {
		if set := m.rooms[room]; set != nil {
			delete(set, c)
			if len(set) == 0 {
				delete(m.rooms, room)
			}
		}
	}
	m.mu.Unlock()
}

// deliver routes via the bus (round-trips through Subscribe → route) when
// configured, else locally.
func (m *Manager) deliver(msg Message) {
	if m.bus != nil {
		_ = m.bus.Publish(context.Background(), msg)
		return
	}
	m.route(msg)
}

// route delivers msg to local connections (room-aware).
func (m *Manager) route(msg Message) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if msg.Room == "" {
		for c := range m.conns {
			c.Send(msg.Data)
		}
		return
	}
	for c := range m.rooms[msg.Room] {
		c.Send(msg.Data)
	}
}

// ConnCount returns the number of active connections.
func (m *Manager) ConnCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.conns)
}

// Close disconnects every connection and closes the bus (graceful shutdown).
func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		m.mu.RLock()
		conns := make([]*Connection, 0, len(m.conns))
		for c := range m.conns {
			conns = append(conns, c)
		}
		m.mu.RUnlock()
		for _, c := range conns {
			c.close()
		}
		if m.bus != nil {
			_ = m.bus.Close()
		}
	})
}
