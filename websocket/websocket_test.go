package websocket_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	websocket "github.com/gorilla/websocket"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
	ws "github.com/yekern/axon/websocket"
)

func wsURL(httpURL string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http")
}

func dial(t *testing.T, url string, header http.Header) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.DefaultDialer.Dial(url, header)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return c
}

func assertRead(t *testing.T, c *websocket.Conn, want string) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, data, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != want {
		t.Fatalf("got %q, want %q", data, want)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met within timeout")
}

func testGuards(t *testing.T) *auth.GuardRegistry {
	t.Helper()
	c, _ := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	g, err := auth.NewGuardRegistry(config.JWTConfig{
		Default: "default",
		Guards: map[string]config.JWTGuardConfig{
			"default": {Secret: "0123456789abcdef0123456789abcdef", Algo: "HS256", Issuer: "axon", Audience: "app", TTL: "2h", RefreshTTL: "720h"},
		},
	}, c)
	if err != nil {
		t.Fatalf("guards: %v", err)
	}
	return g
}

func TestHub(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := ws.NewManager(config.WSConfig{}, nil)
	r := router.NewRouter("")
	r.SetWebSocket(m)
	r.Upgrade("/ws", func(c *router.Context, conn *ws.Connection) {})
	s := httptest.NewServer(r.Handler())
	defer s.Close()

	c1 := dial(t, wsURL(s.URL)+"/ws", nil)
	c2 := dial(t, wsURL(s.URL)+"/ws", nil)
	defer c1.Close()
	defer c2.Close()
	waitFor(t, func() bool { return m.ConnCount() == 2 })

	m.Broadcast([]byte("hello"))
	assertRead(t, c1, "hello")
	assertRead(t, c2, "hello")

	c2.Close()
	waitFor(t, func() bool { return m.ConnCount() == 1 })
	m.Broadcast([]byte("bye"))
	assertRead(t, c1, "bye")
}

func TestManagerCloseWaitsForPumps(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := ws.NewManager(config.WSConfig{}, nil)
	r := router.NewRouter("")
	r.SetWebSocket(m)
	r.Upgrade("/ws", func(c *router.Context, conn *ws.Connection) {})
	s := httptest.NewServer(r.Handler())
	defer s.Close()
	c := dial(t, wsURL(s.URL)+"/ws", nil)
	defer c.Close()
	waitFor(t, func() bool { return m.ConnCount() == 1 && r.ActiveRequests() == 1 })

	closed := make(chan struct{})
	go func() {
		m.CloseWithTimeout(time.Second)
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Manager.CloseWithTimeout did not return")
	}
	waitFor(t, func() bool { return r.ActiveRequests() == 0 })
	if got := m.ConnCount(); got != 0 {
		t.Fatalf("ConnCount after close = %d, want 0", got)
	}
	_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, _, err := c.ReadMessage(); err == nil {
		t.Fatal("client websocket remained open after manager close")
	}
}

func TestRoom(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := ws.NewManager(config.WSConfig{}, nil)
	var mu sync.Mutex
	var conns []*ws.Connection
	r := router.NewRouter("")
	r.SetWebSocket(m)
	r.Upgrade("/ws", func(c *router.Context, conn *ws.Connection) {
		mu.Lock()
		conns = append(conns, conn)
		mu.Unlock()
	})
	s := httptest.NewServer(r.Handler())
	defer s.Close()

	c1 := dial(t, wsURL(s.URL)+"/ws", nil)
	c2 := dial(t, wsURL(s.URL)+"/ws", nil)
	defer c1.Close()
	defer c2.Close()
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(conns) == 2
	})

	m.Join(conns[0], "room")
	m.Join(conns[1], "room")
	m.SendToRoom("room", []byte("room-msg"))
	assertRead(t, c1, "room-msg")
	assertRead(t, c2, "room-msg")

	m.Leave(conns[1], "room")
	m.SendToRoom("room", []byte("after-leave"))
	assertRead(t, c1, "after-leave")
	// c2 left the room and must not receive
	_ = c2.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if _, _, err := c2.ReadMessage(); err == nil {
		t.Fatal("c2 should not receive after leaving the room")
	}
}

func TestAuthUpgrade(t *testing.T) {
	gin.SetMode(gin.TestMode)
	guards := testGuards(t)
	m := ws.NewManager(config.WSConfig{}, nil)
	r := router.NewRouter("")
	r.SetAuthFactories(
		func(mode router.AuthMode, guard string) router.MiddlewareFunc {
			if mode == router.AuthRequired {
				return middleware.AuthRequired(guards, guard)
			}
			return nil
		},
		func(perms []string) router.MiddlewareFunc { return nil },
	)
	r.SetWebSocket(m)
	r.Upgrade("/ws", func(c *router.Context, conn *ws.Connection) {}).Auth()
	s := httptest.NewServer(r.Handler())
	defer s.Close()
	url := wsURL(s.URL) + "/ws"

	// no token → 401 (handshake rejected)
	_, resp, err := websocket.DefaultDialer.Dial(url, nil)
	if err == nil {
		t.Fatal("expected dial without token to fail")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no-token resp = %v", resp)
	}

	// with token → upgraded + broadcast works
	access, _, _ := guards.Default().Sign(&support.Identity{UserID: "u1"})
	header := http.Header{"Authorization": []string{"Bearer " + access}}
	c, _, err := websocket.DefaultDialer.Dial(url, header)
	if err != nil {
		t.Fatalf("dial with token: %v", err)
	}
	defer c.Close()
	waitFor(t, func() bool { return m.ConnCount() == 1 })
	m.Broadcast([]byte("hi"))
	assertRead(t, c, "hi")

	// browser-style subprotocol auth: protocol tokens "Bearer", "<jwt>".
	dialer := *websocket.DefaultDialer
	dialer.Subprotocols = []string{"Bearer", access}
	c2, resp, err := dialer.Dial(url, nil)
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("dial with subprotocol token: %v (status=%d)", err, code)
	}
	defer c2.Close()
	if c2.Subprotocol() != "Bearer" {
		t.Fatalf("negotiated subprotocol = %q, want Bearer", c2.Subprotocol())
	}
	waitFor(t, func() bool { return m.ConnCount() == 2 })
	m.Broadcast([]byte("sub"))
	assertRead(t, c2, "sub")
}

func TestPubSub(t *testing.T) {
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	defer client.Close()

	bus := ws.NewRedisBus(client, "ws:bus")
	received := make(chan ws.Message, 1)
	if err := bus.Subscribe(func(m ws.Message) { received <- m }); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer bus.Close()

	if err := bus.Publish(context.Background(), ws.Message{Room: "r", Data: []byte("x")}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	select {
	case m := <-received:
		if m.Room != "r" || string(m.Data) != "x" {
			t.Fatalf("got %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for pub/sub message")
	}
}

func TestRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := ws.NewManager(config.WSConfig{}, nil)
	r := router.NewRouter("")
	r.SetWebSocket(m)
	r.Upgrade("/ws", func(c *router.Context, conn *ws.Connection) {}).Auth().Perm("ws:connect").Name("ws")

	routes := r.Routes()
	if len(routes) != 1 {
		t.Fatalf("len = %d, want 1", len(routes))
	}
	rt := routes[0]
	if rt.Method != http.MethodGet || rt.Path != "/ws" || rt.Name != "ws" || rt.Auth != router.AuthRequired {
		t.Fatalf("route = %+v", rt)
	}
	if len(rt.Permissions) != 1 || rt.Permissions[0] != "ws:connect" {
		t.Fatalf("perms = %v", rt.Permissions)
	}
}
