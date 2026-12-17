package websocket

import (
	"sync"
	"sync/atomic"
	"time"

	gorilla "github.com/gorilla/websocket"
	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/support"
)

// Connection is one authenticated WebSocket connection. It owns a buffered
// send channel drained by the write pump and a set of joined rooms.
type Connection struct {
	ws        *gorilla.Conn
	manager   *Manager
	id        *support.Identity
	expiresAt time.Time

	send chan []byte

	mu    sync.Mutex
	rooms map[string]struct{}

	msgMu     sync.RWMutex
	onMessage func(*Connection, []byte)

	once sync.Once
	done chan struct{}

	runStarted atomic.Bool
	runDone    chan struct{}
}

func newConnection(ws *gorilla.Conn, m *Manager, id *support.Identity) *Connection {
	var expiresAt time.Time
	if id != nil {
		expiresAt = id.ExpiresAt
	}
	return &Connection{
		ws:        ws,
		manager:   m,
		id:        id,
		expiresAt: expiresAt,
		send:      make(chan []byte, 256),
		rooms:     make(map[string]struct{}),
		done:      make(chan struct{}),
		runDone:   make(chan struct{}),
	}
}

func (c *Connection) identityValid() bool {
	if !c.expiresAt.IsZero() && !time.Now().Before(c.expiresAt) {
		return false
	}
	if c.id != nil && c.manager != nil {
		return c.manager.identityAllowed(c.id)
	}
	return true
}

// Identity returns the authenticated identity bound to this connection.
func (c *Connection) Identity() *support.Identity { return c.id }

// OnMessage registers a callback for inbound text/binary frames. The handler
// runs on the connection's read pump goroutine, so blocking it also stops
// reading and pong processing; dispatch long work to another goroutine. Call
// before Run (normally inside the Router.Upgrade onConnect callback); passing
// nil clears the handler. Handler panics are recovered and logged.
func (c *Connection) OnMessage(fn func(*Connection, []byte)) {
	c.msgMu.Lock()
	c.onMessage = fn
	c.msgMu.Unlock()
}

func (c *Connection) dispatchInbound(data []byte) {
	c.msgMu.RLock()
	fn := c.onMessage
	c.msgMu.RUnlock()
	if fn == nil {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			logger.Error("websocket: inbound message handler panic",
				zap.Any("panic", p), zap.Stack("stack"))
		}
	}()
	fn(c, data)
}

// Send enqueues data for the write pump (non-blocking; drops when the buffer
// is full).
func (c *Connection) Send(data []byte) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	if !c.identityValid() {
		return false
	}
	select {
	case c.send <- data:
		return true
	default:
		return false
	}
}

// run starts the write pump goroutine and blocks in the read pump until the
// connection closes.
func (c *Connection) run() {
	if !c.runStarted.CompareAndSwap(false, true) {
		return
	}
	defer func() {
		if c.runDone != nil {
			close(c.runDone)
		}
	}()
	if !c.expiresAt.IsZero() {
		go c.watchExpiry()
	}
	var writeWG sync.WaitGroup
	writeWG.Add(1)
	go func() {
		defer writeWG.Done()
		c.writePump()
	}()
	c.readPump()
	writeWG.Wait()
}

// watchExpiry closes the connection as soon as the access token expires, even
// when the client is idle and the heartbeat interval is long.
func (c *Connection) watchExpiry() {
	delay := time.Until(c.expiresAt)
	if delay <= 0 {
		c.close()
		return
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		c.close()
	case <-c.done:
	}
}

func (c *Connection) writePump() {
	ticker := time.NewTicker(c.manager.heartbeat)
	defer ticker.Stop()
	defer c.close()
	writeWait := c.manager.heartbeat * 2
	for {
		select {
		case msg := <-c.send:
			if !c.identityValid() {
				return
			}
			_ = c.ws.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.ws.WriteMessage(gorilla.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			if !c.identityValid() {
				return
			}
			_ = c.ws.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.ws.WriteMessage(gorilla.PingMessage, nil); err != nil {
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *Connection) readPump() {
	defer c.close()
	pongWait := c.manager.heartbeat * 2
	c.ws.SetReadLimit(512 * 1024)
	deadline := time.Now().Add(pongWait)
	if !c.expiresAt.IsZero() && c.expiresAt.Before(deadline) {
		deadline = c.expiresAt
	}
	_ = c.ws.SetReadDeadline(deadline)
	c.ws.SetPongHandler(func(string) error {
		if !c.identityValid() {
			return gorilla.ErrCloseSent
		}
		next := time.Now().Add(pongWait)
		if !c.expiresAt.IsZero() && c.expiresAt.Before(next) {
			next = c.expiresAt
		}
		return c.ws.SetReadDeadline(next)
	})
	for {
		_, data, err := c.ws.ReadMessage()
		if err != nil {
			return
		}
		if !c.identityValid() {
			return
		}
		c.dispatchInbound(data)
	}
}

// Close closes the connection (idempotent); used to clean up a failed setup.
func (c *Connection) Close() { c.close() }

// close is idempotent: signals the pumps, unregisters, and closes the socket.
func (c *Connection) close() {
	c.once.Do(func() {
		close(c.done)
		c.manager.unregister(c)
		// Best-effort close frame so the peer sees 1000 (normal) rather than
		// 1006 (abnormal); WriteControl is safe alongside the write pump.
		_ = c.ws.WriteControl(gorilla.CloseMessage,
			gorilla.FormatCloseMessage(gorilla.CloseNormalClosure, ""), time.Now().Add(time.Second))
		_ = c.ws.Close()
	})
}

func (c *Connection) join(room string) {
	c.mu.Lock()
	c.rooms[room] = struct{}{}
	c.mu.Unlock()
}

func (c *Connection) leave(room string) {
	c.mu.Lock()
	delete(c.rooms, room)
	c.mu.Unlock()
}

// roomsList snapshots the joined rooms (for unregister cleanup).
func (c *Connection) roomsList() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.rooms))
	for r := range c.rooms {
		out = append(out, r)
	}
	return out
}
