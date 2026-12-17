package websocket_test

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	gorilla "github.com/gorilla/websocket"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/router"
	ws "github.com/yekern/axon/websocket"
)

func TestInboundMessageHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := ws.NewManager(config.WSConfig{}, nil)
	r := router.NewRouter("")
	r.SetWebSocket(m)
	r.Upgrade("/ws", func(_ *router.Context, conn *ws.Connection) {
		conn.OnMessage(func(c *ws.Connection, data []byte) {
			c.Send(append([]byte("echo:"), data...))
		})
	})
	s := httptest.NewServer(r.Handler())
	defer s.Close()

	c := dial(t, wsURL(s.URL)+"/ws", nil)
	defer c.Close()
	waitFor(t, func() bool { return m.ConnCount() == 1 })

	if err := c.WriteMessage(gorilla.TextMessage, []byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	assertRead(t, c, "echo:hello")
	if err := c.WriteMessage(gorilla.BinaryMessage, []byte("bin")); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	assertRead(t, c, "echo:bin")
}
