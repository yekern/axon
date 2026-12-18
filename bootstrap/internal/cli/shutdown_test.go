package cli

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	gorilla "github.com/gorilla/websocket"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/runtime"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	axonlogger "github.com/yekern/axon/logger"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/session"
	ws "github.com/yekern/axon/websocket"
)

func startShutdownTestServer(t *testing.T, h http.Handler, baseCtx context.Context) (*http.Server, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{
		Handler:     h,
		BaseContext: func(net.Listener) context.Context { return baseCtx },
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return srv, "http://" + ln.Addr().String()
}

func waitShutdownSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func waitShutdownCondition(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestShutdownServerCancelsSlowHandlerBeforeCleanup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := axon.NewApplication("shutdown-slow", "0.0.0")
	r := router.NewRouter("")
	app.SetRouter(r)

	var mu sync.Mutex
	var timeline []string
	record := func(event string) {
		mu.Lock()
		timeline = append(timeline, event)
		mu.Unlock()
	}
	started := make(chan struct{})
	handlerDone := make(chan struct{})
	r.GET("/slow", func(c *router.Context) {
		record("handler-start")
		close(started)
		select {
		case <-c.Request.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
		// Simulate post-handler work (e.g. session save) that must finish before
		// close hooks tear down shared resources.
		time.Sleep(40 * time.Millisecond)
		record("handler-end")
		close(handlerDone)
	})
	app.OnClose(func() { record("cleanup") })

	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	srv, addr := startShutdownTestServer(t, r.Handler(), baseCtx)

	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		resp, err := http.Get(addr + "/slow")
		if err == nil {
			resp.Body.Close()
		}
	}()
	waitShutdownSignal(t, started, "slow handler start")

	begin := time.Now()
	shutdownServer(srv, app, cancelBase, 100*time.Millisecond, func() {
		runtime.CloseApplication(app)
	})
	if elapsed := time.Since(begin); elapsed > 2*time.Second {
		t.Fatalf("shutdown took %s, want bounded wait", elapsed)
	}
	select {
	case <-handlerDone:
	default:
		t.Fatal("shutdown returned before slow handler exited")
	}
	select {
	case <-clientDone:
	case <-time.After(time.Second):
		t.Fatal("client request did not finish")
	}

	mu.Lock()
	defer mu.Unlock()
	endIdx, cleanupIdx := -1, -1
	for i, ev := range timeline {
		switch ev {
		case "handler-end":
			endIdx = i
		case "cleanup":
			cleanupIdx = i
		}
	}
	if endIdx < 0 || cleanupIdx < 0 || cleanupIdx < endIdx {
		t.Fatalf("event order = %v, want handler-end before cleanup", timeline)
	}
}

type shutdownTrackingCache struct {
	cache.CacheInterface
	closed     atomic.Bool
	wroteAfter atomic.Bool
}

func (c *shutdownTrackingCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if c.closed.Load() {
		c.wroteAfter.Store(true)
	}
	return c.CacheInterface.Set(ctx, key, value, ttl)
}

func TestShutdownServerWaitsForSessionSaveBeforeResourceClose(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tracked := &shutdownTrackingCache{CacheInterface: base}
	sm := session.New(tracked, config.SessionConfig{
		CookieName: "axon_session", TTL: 60, HttpOnly: true, SameSite: "lax", Path: "/",
	})

	app := axon.NewApplication("shutdown-session", "0.0.0")
	r := router.NewRouter("")
	app.SetRouter(r)
	r.Use(middleware.Session(sm))
	started := make(chan struct{})
	r.GET("/set", func(c *router.Context) {
		c.Session().Set("k", "v")
		close(started)
		<-c.Request.Context().Done()
	})
	app.OnClose(func() { tracked.closed.Store(true) })

	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	srv, addr := startShutdownTestServer(t, r.Handler(), baseCtx)
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		resp, err := http.Get(addr + "/set")
		if err == nil {
			resp.Body.Close()
		}
	}()
	waitShutdownSignal(t, started, "session handler start")

	shutdownServer(srv, app, cancelBase, 50*time.Millisecond, func() {
		runtime.CloseApplication(app)
	})
	select {
	case <-clientDone:
	case <-time.After(time.Second):
		t.Fatal("session client request did not finish")
	}
	if tracked.wroteAfter.Load() {
		t.Fatal("session Save wrote to cache after resource close hook ran")
	}
}

func TestShutdownServerLogsWaitActiveTimeoutBeforeCleanup(t *testing.T) {
	old := axonlogger.Snapshot()
	logPath := filepath.Join(t.TempDir(), "shutdown.log")
	if err := axonlogger.Init(config.LogConfig{
		Level: "error", Format: "json", Output: "file",
		File: config.LogFileConfig{Path: logPath, MaxSize: 1, MaxAge: 1, MaxBackups: 1},
	}); err != nil {
		t.Fatalf("logger.Init: %v", err)
	}
	t.Cleanup(func() {
		axonlogger.Sync()
		axonlogger.Restore(old)
	})

	gin.SetMode(gin.TestMode)
	app := axon.NewApplication("shutdown-blocked", "0.0.0")
	r := router.NewRouter("")
	app.SetRouter(r)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	handlerDone := make(chan struct{})
	r.GET("/blocked", func(c *router.Context) {
		close(started)
		<-release // deliberately ignores request context cancellation
		close(handlerDone)
	})

	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	srv, addr := startShutdownTestServer(t, r.Handler(), baseCtx)
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		resp, err := http.Get(addr + "/blocked")
		if err == nil {
			resp.Body.Close()
		}
	}()
	waitShutdownSignal(t, started, "blocked handler start")

	var cleanups atomic.Int32
	var activeDuringCleanup atomic.Int32
	begin := time.Now()
	shutdownServer(srv, app, cancelBase, 50*time.Millisecond, func() {
		cleanups.Add(1)
		activeDuringCleanup.Store(int32(r.ActiveRequests()))
	})
	if elapsed := time.Since(begin); elapsed > 2*time.Second {
		t.Fatalf("shutdown took %s, want bounded wait", elapsed)
	}
	if cleanups.Load() != 1 {
		t.Fatalf("cleanup calls = %d, want 1", cleanups.Load())
	}
	if got := activeDuringCleanup.Load(); got != 1 {
		t.Fatalf("active handlers during cleanup = %d, want 1", got)
	}
	select {
	case <-handlerDone:
		t.Fatal("blocked handler exited before release")
	default:
	}

	axonlogger.Sync()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read shutdown log: %v", err)
	}
	logText := string(data)
	if !strings.Contains(logText, "http shutdown timed out waiting for active handlers") {
		t.Fatalf("missing WaitActive timeout log:\n%s", logText)
	}
	if !strings.Contains(logText, `"active_handlers":1`) {
		t.Fatalf("timeout log missing active handler count:\n%s", logText)
	}
	if !strings.Contains(logText, "context deadline exceeded") {
		t.Fatalf("timeout log missing WaitActive error:\n%s", logText)
	}

	unblock()
	select {
	case <-handlerDone:
	case <-time.After(time.Second):
		t.Fatal("blocked handler did not finish after release")
	}
	select {
	case <-clientDone:
	case <-time.After(time.Second):
		t.Fatal("blocked client request did not finish")
	}
	waitShutdownCondition(t, "active requests drained", func() bool { return r.ActiveRequests() == 0 })
}

func TestShutdownServerClosesWebSocketBeforeResourceCleanup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := axon.NewApplication("shutdown-ws", "0.0.0")
	r := router.NewRouter("")
	wsMgr := ws.NewManager(config.WSConfig{Heartbeat: 30, HandshakeTimeout: 5}, nil)
	r.SetWebSocket(wsMgr)
	app.SetWebSocket(wsMgr)
	app.SetRouter(r)
	r.Upgrade("/ws", func(c *router.Context, conn *ws.Connection) {
		conn.OnMessage(func(*ws.Connection, []byte) {})
	})
	var cleanupViolation atomic.Bool
	// Resource cleanup hook is registered first; manager close hook second, so
	// LIFO app.Close runs ws close first and this check after it.
	app.OnClose(func() {
		if r.ActiveRequests() != 0 || wsMgr.ConnCount() != 0 {
			cleanupViolation.Store(true)
		}
	})
	app.OnClose(func() { wsMgr.Close() })

	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	srv, addr := startShutdownTestServer(t, r.Handler(), baseCtx)
	wsURL := "ws" + strings.TrimPrefix(addr, "http") + "/ws"
	client, _, err := gorilla.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("websocket dial: %v", err)
	}
	defer client.Close()
	waitShutdownCondition(t, "websocket connection active", func() bool {
		return wsMgr.ConnCount() == 1 && r.ActiveRequests() == 1
	})

	shutdownServer(srv, app, cancelBase, 100*time.Millisecond, func() {
		runtime.CloseApplication(app)
	})
	if cleanupViolation.Load() {
		t.Fatal("resource cleanup ran while websocket handler was still active")
	}
	if got := r.ActiveRequests(); got != 0 {
		t.Fatalf("ActiveRequests after shutdown = %d, want 0", got)
	}
	if got := wsMgr.ConnCount(); got != 0 {
		t.Fatalf("ConnCount after shutdown = %d, want 0", got)
	}
	_ = client.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, _, err := client.ReadMessage(); err == nil {
		t.Fatal("websocket remained open after shutdown")
	}
}
