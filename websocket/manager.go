// Package websocket provides long-connection management (hub) with room-based
// broadcast and cross-instance delivery via a redis pub/sub bus (websocket.md).
package websocket

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	gorilla "github.com/gorilla/websocket"
	"go.uber.org/zap"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/support"
)

const (
	defaultWSCloseTimeout    = 2 * time.Second
	defaultBusPublishTimeout = 2 * time.Second
)

// Manager is the in-process hub: it tracks connections and rooms and routes
// broadcasts (locally, or through the bus when one is configured).
type Manager struct {
	upgrader  gorilla.Upgrader
	heartbeat time.Duration
	bus       Bus

	instanceID     string
	allowedOrigins []string

	mu     sync.RWMutex
	closed bool
	conns  map[*Connection]struct{}
	rooms  map[string]map[*Connection]struct{}

	closeOnce         sync.Once
	closeTimeout      time.Duration
	busPublishTimeout time.Duration

	validatorMu       sync.RWMutex
	identityValidator func(*support.Identity) bool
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
		heartbeat:         heartbeat,
		bus:               bus,
		instanceID:        uuid.NewString(),
		allowedOrigins:    cfg.AllowedOrigins,
		conns:             make(map[*Connection]struct{}),
		rooms:             make(map[string]map[*Connection]struct{}),
		closeTimeout:      defaultWSCloseTimeout,
		busPublishTimeout: defaultBusPublishTimeout,
	}
	m.upgrader = gorilla.Upgrader{
		ReadBufferSize:   1024,
		WriteBufferSize:  1024,
		HandshakeTimeout: handshake,
		// Origin is not the auth boundary (the router's auth middleware
		// validates the token before upgrade), but it still gates cross-site
		// hijacking when an allowed-origins list is configured.
		CheckOrigin: m.checkOrigin,
	}
	if bus != nil {
		if err := bus.Subscribe(m.handleBusMessage); err != nil {
			logger.Error("websocket: bus subscribe failed", zap.Error(err))
		}
	}
	return m
}

// checkOrigin accepts empty-Origin non-browser clients and same-origin browser
// handshakes. Cross-origin browser handshakes are rejected unless explicitly
// allowlisted in ws.allowed_origins ("*" is an explicit opt-in to allow all).
func (m *Manager) checkOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	if r.Host != "" && strings.EqualFold(u.Host, r.Host) {
		return true
	}
	trimmedOrigin := strings.TrimSuffix(origin, "/")
	for _, allowed := range m.allowedOrigins {
		allowed = strings.TrimSpace(allowed)
		if allowed == "" {
			continue
		}
		if allowed == "*" {
			return true
		}
		if strings.EqualFold(strings.TrimSuffix(allowed, "/"), trimmedOrigin) {
			return true
		}
	}
	return false
}

// Upgrade upgrades the HTTP request to a WebSocket connection and registers
// it. The caller runs Run to start the pumps.
func (m *Manager) Upgrade(w http.ResponseWriter, r *http.Request, id *support.Identity) (*Connection, error) {
	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		return nil, errors.New("websocket: manager closed")
	}
	if id != nil && !m.identityAllowed(id) {
		http.Error(w, "websocket: identity expired or revoked", http.StatusUnauthorized)
		return nil, errors.New("websocket: identity expired or revoked")
	}
	var responseHeader http.Header
	if proto := m.selectAuthSubprotocol(r); proto != "" {
		responseHeader = http.Header{"Sec-Websocket-Protocol": []string{proto}}
	}
	wsConn, err := m.upgrader.Upgrade(w, r, responseHeader)
	if err != nil {
		return nil, err
	}
	c := newConnection(wsConn, m, id)
	if !m.register(c) {
		c.close()
		return nil, errors.New("websocket: manager closed")
	}
	return c, nil
}

// selectAuthSubprotocol picks the Sec-WebSocket-Protocol value to echo in the
// 101 response so browser WebSocket handshakes that authenticate via
// subprotocol ("Bearer", "<token>" or a single JWT token) succeed.
func (m *Manager) selectAuthSubprotocol(r *http.Request) string {
	var protocols []string
	for _, line := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, p := range strings.Split(line, ",") {
			if p = strings.TrimSpace(p); p != "" {
				protocols = append(protocols, p)
			}
		}
	}
	for _, p := range protocols {
		if strings.EqualFold(p, "Bearer") {
			return p
		}
	}
	for _, p := range protocols {
		if strings.Count(p, ".") == 2 && !strings.Contains(p, " ") {
			return p
		}
	}
	return ""
}

// Run starts the connection's read/write pumps and blocks until it closes.
func (m *Manager) Run(c *Connection) { c.run() }

// SetIdentityValidator installs an optional revocation/authorization check
// evaluated during upgrades, sends and heartbeat ticks. Returning false closes
// the connection; nil disables the hook. Access tokens remain valid until
// ExpiresAt, so this hook is the place to enforce an external denylist.
func (m *Manager) SetIdentityValidator(fn func(*support.Identity) bool) {
	m.validatorMu.Lock()
	m.identityValidator = fn
	m.validatorMu.Unlock()
}

// DisconnectUser closes every active connection authenticated as userID and
// returns the number of connections closed. It is an immediate revocation
// escape hatch for live connections.
func (m *Manager) DisconnectUser(userID string) int {
	if userID == "" {
		return 0
	}
	m.mu.RLock()
	matches := make([]*Connection, 0)
	for c := range m.conns {
		if id := c.Identity(); id != nil && id.UserID == userID {
			matches = append(matches, c)
		}
	}
	m.mu.RUnlock()
	for _, c := range matches {
		c.close()
	}
	return len(matches)
}

func (m *Manager) identityAllowed(id *support.Identity) bool {
	if id == nil {
		return true
	}
	if !id.ExpiresAt.IsZero() && !time.Now().Before(id.ExpiresAt) {
		return false
	}
	m.validatorMu.RLock()
	fn := m.identityValidator
	m.validatorMu.RUnlock()
	if fn != nil && !fn(id) {
		return false
	}
	return true
}

// Join adds c to room. Empty room names are ignored (an empty Room on a bus
// message is the broadcast sentinel).
func (m *Manager) Join(c *Connection, room string) {
	if c == nil || room == "" {
		return
	}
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

// Leave removes c from room. Lock order is m.mu then c.mu, consistent with
// Join and unregister, so room/connection state cannot diverge.
func (m *Manager) Leave(c *Connection, room string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.leave(room)
	if set := m.rooms[room]; set != nil {
		delete(set, c)
		if len(set) == 0 {
			delete(m.rooms, room)
		}
	}
}

// Broadcast sends data to every connection (cross-instance when a bus is set).
func (m *Manager) Broadcast(data []byte) {
	m.deliver(Message{Data: data})
}

// SendToRoom sends data to every connection joined to room. An empty room
// name is ignored (it is the broadcast sentinel in route/bus messages).
func (m *Manager) SendToRoom(room string, data []byte) {
	if room == "" {
		return
	}
	m.deliver(Message{Room: room, Data: data})
}

// SendToUser sends data to every connection authenticated as userID
// (cross-instance when a bus is configured).
func (m *Manager) SendToUser(userID string, data []byte) {
	if userID == "" {
		return
	}
	m.deliver(Message{User: userID, Data: data})
}

func (m *Manager) register(c *Connection) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	m.conns[c] = struct{}{}
	return true
}

func (m *Manager) unregister(c *Connection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.conns, c)
	// Snapshot rooms while holding m.mu (before c.mu), the same order Join and
	// Leave use, so a concurrent Join cannot leave c lingering in a room.
	for _, room := range c.roomsList() {
		if set := m.rooms[room]; set != nil {
			delete(set, c)
			if len(set) == 0 {
				delete(m.rooms, room)
			}
		}
	}
}

// deliver routes locally AND publishes to the bus (tagged with this instance's
// id). Local delivery is immediate and independent of the bus; remote instances
// receive it via Subscribe → handleBusMessage, which skips self-echo.
func (m *Manager) deliver(msg Message) {
	m.route(msg)
	if m.bus != nil {
		msg.Origin = m.instanceID
		timeout := m.busPublishTimeout
		if timeout <= 0 {
			timeout = defaultBusPublishTimeout
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		err := m.bus.Publish(ctx, msg)
		cancel()
		if err != nil {
			logger.Error("websocket: bus publish failed", zap.Error(err))
		}
	}
}

// handleBusMessage is the bus subscribe callback: it delivers remote messages
// and drops self-echo (already delivered locally by deliver).
func (m *Manager) handleBusMessage(msg Message) {
	if msg.Origin == m.instanceID {
		return
	}
	m.route(msg)
}

// route delivers msg to local connections (room-aware).
func (m *Manager) route(msg Message) {
	m.mu.RLock()
	var targets []*Connection
	if msg.User != "" {
		for c := range m.conns {
			if id := c.Identity(); id != nil && id.UserID == msg.User {
				targets = append(targets, c)
			}
		}
	} else if msg.Room == "" {
		targets = make([]*Connection, 0, len(m.conns))
		for c := range m.conns {
			targets = append(targets, c)
		}
	} else {
		for c := range m.rooms[msg.Room] {
			targets = append(targets, c)
		}
	}
	m.mu.RUnlock()
	for _, c := range targets {
		c.Send(msg.Data)
	}
}

// ConnCount returns the number of active connections.
func (m *Manager) ConnCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.conns)
}

// Close disconnects every connection and closes the bus (graceful shutdown),
// waiting up to the manager's default close timeout for in-flight connection
// pumps to exit.
func (m *Manager) Close() {
	m.CloseWithTimeout(m.closeTimeout)
}

// CloseWithTimeout disconnects every connection and closes the bus. It waits
// for started read/write pumps to exit until timeout expires, then returns even
// if a misbehaving connection handler is still stuck (bounded shutdown policy).
func (m *Manager) CloseWithTimeout(timeout time.Duration) {
	if timeout < 0 {
		timeout = 0
	}
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		conns := make([]*Connection, 0, len(m.conns))
		for c := range m.conns {
			conns = append(conns, c)
		}
		m.mu.Unlock()

		// Close the bus concurrently with the sockets so a slow/blocked bus
		// implementation cannot add a serial tail to shutdown; both are bounded
		// by the same deadline below.
		var busDone chan struct{}
		if m.bus != nil {
			busDone = make(chan struct{})
			go func() {
				defer close(busDone)
				_ = m.bus.Close()
			}()
		}

		deadline := time.Now().Add(timeout)
		var closeWG sync.WaitGroup
		for _, c := range conns {
			closeWG.Add(1)
			go func(c *Connection) {
				defer closeWG.Done()
				c.close()
			}(c)
		}
		waitUntil := func(ch <-chan struct{}) {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return
			}
			timer := time.NewTimer(remaining)
			defer timer.Stop()
			select {
			case <-ch:
			case <-timer.C:
			}
		}
		closeDone := make(chan struct{})
		go func() {
			closeWG.Wait()
			close(closeDone)
		}()
		waitUntil(closeDone)
		for _, c := range conns {
			if !c.runStarted.Load() {
				continue
			}
			waitUntil(c.runDone)
		}
		// Ensure the close goroutines themselves completed if time remains.
		waitUntil(closeDone)
		if busDone != nil {
			waitUntil(busDone)
		}
	})
}
