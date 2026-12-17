package axon

import "github.com/yekern/axon/websocket"

// WebSocket returns the websocket hub, or nil before bootstrap.
func (a *Application) WebSocket() *websocket.Manager { return a.ws }

// SetWebSocket stores the assembled websocket hub.
func (a *Application) SetWebSocket(m *websocket.Manager) error {
	return a.setNonCoreDependency("websocket", func() { a.ws = m })
}
