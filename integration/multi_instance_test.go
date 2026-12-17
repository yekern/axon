package integration_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	gorilla "github.com/gorilla/websocket"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/cron"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/websocket"
)

// TestMain doubles as a child-process serve entry for the SIGTERM integration
// test. Normal test runs execute m.Run() unchanged.
func TestMain(m *testing.M) {
	if os.Getenv("AXON_IT_SERVE_HELPER") == "1" {
		cfgPath := os.Getenv("AXON_IT_CONFIG")
		root, err := bootstrap.NewRootCommand(bootstrap.Options{Name: "it", Version: "0.0.0"})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		root.SetArgs([]string{"serve", "--config", cfgPath})
		if err := root.Execute(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func requireRedis(t *testing.T) string {
	t.Helper()
	addr := strings.TrimSpace(os.Getenv("AXON_TEST_REDIS_ADDR"))
	if addr == "" {
		t.Skip("real Redis integration skipped: AXON_TEST_REDIS_ADDR is not set")
	}
	client := goredis.NewClient(&goredis.Options{Addr: addr, DialTimeout: 2 * time.Second, MaxRetries: 0})
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Skipf("real Redis integration skipped: AXON_TEST_REDIS_ADDR=%s unreachable: %v", addr, err)
	}
	return addr
}

func TestMultiInstanceRedisStreams(t *testing.T) {
	addr := requireRedis(t)
	c1 := goredis.NewClient(&goredis.Options{Addr: addr})
	c2 := goredis.NewClient(&goredis.Options{Addr: addr})
	defer c1.Close()
	defer c2.Close()

	topic := fmt.Sprintf("axon-it-stream-%d", time.Now().UnixNano())
	const group = "it-group"
	cfg := config.QueueConfig{
		Driver:   "redis",
		RetryMax: 2,
		Redis: config.RedisQueueConfig{
			Stream:       topic,
			Group:        group,
			StreamMaxLen: 5,
		},
	}
	q1, err := queue.New(cfg, c1)
	if err != nil {
		t.Fatalf("queue.New q1: %v", err)
	}
	q2, err := queue.New(cfg, c2)
	if err != nil {
		t.Fatalf("queue.New q2: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer c1.Del(context.Background(), topic, topic+":delay", topic+":delay:data")
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("m%d", i)
		if err := q1.Publish(ctx, topic, &queue.Message{ID: id, Body: []byte(id)}); err != nil {
			t.Fatalf("publish %s: %v", id, err)
		}
	}
	// Two identical payloads/IDs must remain two distinct stream entries.
	for i := 0; i < 2; i++ {
		if err := q1.Publish(ctx, topic, &queue.Message{ID: "dup", Body: []byte("dup")}); err != nil {
			t.Fatalf("publish dup: %v", err)
		}
	}
	if n, err := c1.XLen(ctx, topic).Result(); err != nil || n != 5 {
		t.Fatalf("stream length = %d, err=%v; want 5 (MAXLEN retention)", n, err)
	}

	var mu sync.Mutex
	seen := make(map[string]int)
	received := make(chan struct{}, 5)
	handler := func(_ context.Context, m *queue.Message) error {
		mu.Lock()
		seen[m.ID]++
		mu.Unlock()
		received <- struct{}{}
		return nil
	}
	var wg sync.WaitGroup
	for _, q := range []queue.Queue{q1, q2} {
		wg.Add(1)
		go func(q queue.Queue) {
			defer wg.Done()
			_ = q.Consume(ctx, topic, group, handler, queue.WithConcurrency(1))
		}(q)
	}
	for i := 0; i < 5; i++ {
		select {
		case <-received:
		case <-time.After(8 * time.Second):
			t.Fatalf("timed out waiting for stream messages (%d/5)", i)
		}
	}
	time.Sleep(150 * time.Millisecond)
	cancel()
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 4 || seen["dup"] != 2 || seen["m4"] != 1 || seen["m5"] != 1 {
		t.Fatalf("delivered messages = %v, want last 5 entries with 2 distinct dup messages", seen)
	}
}

func TestMultiInstanceCronAndSessionSharedRedis(t *testing.T) {
	addr := requireRedis(t)
	c1 := goredis.NewClient(&goredis.Options{Addr: addr})
	c2 := goredis.NewClient(&goredis.Options{Addr: addr})
	defer c1.Close()
	defer c2.Close()
	cacheA, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, c1)
	if err != nil {
		t.Fatalf("cache A: %v", err)
	}
	cacheB, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, c2)
	if err != nil {
		t.Fatalf("cache B: %v", err)
	}

	// Session sharing across two independent managers/Redis clients.
	gin.SetMode(gin.TestMode)
	sessionCfg := config.SessionConfig{CookieName: "it_session", TTL: 60, HttpOnly: true, SameSite: "lax", Path: "/"}
	mgrA := session.New(cacheA, sessionCfg)
	mgrB := session.New(cacheB, sessionCfg)
	recA := httptest.NewRecorder()
	gcA, _ := gin.CreateTestContext(recA)
	gcA.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	sA := mgrA.From(gcA)
	if sA == nil {
		t.Fatal("mgrA.From returned nil")
	}
	sA.Set("user", "alice")
	if err := mgrA.Save(gcA, sA); err != nil {
		t.Fatalf("mgrA.Save: %v", err)
	}
	var cookie *http.Cookie
	for _, ck := range recA.Result().Cookies() {
		if ck.Name == "it_session" {
			cookie = ck
		}
	}
	if cookie == nil {
		t.Fatal("mgrA.Save did not emit session cookie")
	}
	reqB := httptest.NewRequest(http.MethodGet, "/", nil)
	reqB.AddCookie(cookie)
	recB := httptest.NewRecorder()
	gcB, _ := gin.CreateTestContext(recB)
	gcB.Request = reqB
	sB := mgrB.From(gcB)
	if sB == nil {
		t.Fatal("mgrB.From returned nil")
	}
	if v, ok := sB.Get("user"); !ok || v != "alice" {
		t.Fatalf("shared session user = %v, %v; want alice", v, ok)
	}

	// Cron leader lease across two schedulers sharing Redis.
	var aRuns, bRuns atomic.Int32
	cronCfg := config.CronConfig{Enabled: true, LockTTL: 5}
	schedA := cron.New(cronCfg, zap.NewNop(), cacheA)
	schedB := cron.New(cronCfg, zap.NewNop(), cacheB)
	defer schedA.Stop()
	defer schedB.Stop()
	jobName := fmt.Sprintf("axon-it-cron-%d", time.Now().UnixNano())
	if err := schedA.Add("* * * * * *", jobName, func(context.Context) error {
		aRuns.Add(1)
		return nil
	}); err != nil {
		t.Fatalf("schedA.Add: %v", err)
	}
	if err := schedB.Add("* * * * * *", jobName, func(context.Context) error {
		bRuns.Add(1)
		return nil
	}); err != nil {
		t.Fatalf("schedB.Add: %v", err)
	}
	schedA.Start()
	schedB.Start()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if aRuns.Load()+bRuns.Load() >= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	total := aRuns.Load() + bRuns.Load()
	if total < 2 {
		t.Fatalf("cron runs = %d (a=%d b=%d), want >= 2 ticks", total, aRuns.Load(), bRuns.Load())
	}
	if aRuns.Load() > 0 && bRuns.Load() > 0 {
		t.Fatalf("cron ran on both instances (a=%d b=%d); leader lease failed", aRuns.Load(), bRuns.Load())
	}
}

func TestMultiInstanceWebsocketBus(t *testing.T) {
	addr := requireRedis(t)
	c1 := goredis.NewClient(&goredis.Options{Addr: addr})
	c2 := goredis.NewClient(&goredis.Options{Addr: addr})
	defer c1.Close()
	defer c2.Close()
	channel := fmt.Sprintf("axon-it-ws-%d", time.Now().UnixNano())
	busA := websocket.NewRedisBus(c1, channel)
	busB := websocket.NewRedisBus(c2, channel)
	defer busA.Close()
	defer busB.Close()
	mA := websocket.NewManager(config.WSConfig{}, busA)
	mB := websocket.NewManager(config.WSConfig{}, busB)
	defer mA.Close()
	defer mB.Close()

	r := router.NewRouter("")
	r.SetWebSocket(mA)
	r.Upgrade("/ws", func(*router.Context, *websocket.Connection) {})
	srv := httptest.NewServer(r.Handler())
	defer srv.Close()
	wsAddr := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := gorilla.DefaultDialer.Dial(wsAddr, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	defer conn.Close()
	waitCondition(t, 3*time.Second, func() bool { return mA.ConnCount() == 1 })
	time.Sleep(150 * time.Millisecond) // allow Redis pub/sub subscription to become active
	mB.Broadcast([]byte("cross-instance-ws"))
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read cross-instance websocket message: %v", err)
	}
	if string(data) != "cross-instance-ws" {
		t.Fatalf("websocket data = %q, want cross-instance-ws", data)
	}
}

func TestMultiInstanceDatabaseQueueLease(t *testing.T) {
	dir := t.TempDir()
	dsn := "file:" + filepath.Join(dir, "queue.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	connCfg := config.DatabaseConnection{Driver: "sqlite", Database: dsn, MaxOpenConns: 4}
	db1, err := database.NewGorm(connCfg, 0)
	if err != nil {
		t.Fatalf("open db1: %v", err)
	}
	db2, err := database.NewGorm(connCfg, 0)
	if err != nil {
		t.Fatalf("open db2: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db1.DB(); err == nil {
			_ = sqlDB.Close()
		}
		if sqlDB, err := db2.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	table := fmt.Sprintf("it_queue_jobs_%d", time.Now().UnixNano())
	cfg := config.QueueConfig{
		Driver:   "database",
		RetryMax: 1,
		Database: config.QueueDatabaseConfig{Table: table, PollInterval: 10 * time.Millisecond},
	}
	q1, err := queue.NewWithDeps(cfg, queue.Deps{DB: db1, Env: "local"})
	if err != nil {
		t.Fatalf("queue q1: %v", err)
	}
	q2, err := queue.NewWithDeps(cfg, queue.Deps{DB: db2, Env: "local"})
	if err != nil {
		t.Fatalf("queue q2: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	topic := "it-db-topic"
	seen := make(map[string]int)
	var mu sync.Mutex
	done := make(chan struct{}, 8)
	handler := func(_ context.Context, m *queue.Message) error {
		mu.Lock()
		seen[string(m.Body)]++
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		done <- struct{}{}
		return nil
	}
	var wg sync.WaitGroup
	for _, q := range []queue.Queue{q1, q2} {
		wg.Add(1)
		go func(q queue.Queue) {
			defer wg.Done()
			_ = q.Consume(ctx, topic, "g", handler, queue.WithConcurrency(1))
		}(q)
	}
	time.Sleep(80 * time.Millisecond)
	for i := 0; i < 8; i++ {
		id := fmt.Sprintf("job-%d", i)
		if err := q1.Publish(ctx, topic, &queue.Message{ID: id, Body: []byte(id)}); err != nil {
			t.Fatalf("publish %s: %v", id, err)
		}
	}
	for i := 0; i < 8; i++ {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for database queue jobs (%d/8)", i)
		}
	}
	time.Sleep(150 * time.Millisecond)
	cancel()
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 8 {
		t.Fatalf("database queue delivered = %v, want 8 unique jobs", seen)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("database queue job %s delivered %d times, want exactly once", id, n)
		}
	}
}

func TestMultiInstanceSIGTERMDrain(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	defer mr.Close()
	dir := t.TempDir()
	cfgPath := writeIntegrationConfig(t, dir, mr.Addr())
	ports := []int{freePort(t), freePort(t)}
	type child struct {
		cmd    *exec.Cmd
		log    *os.File
		exited chan struct{}
		err    error
	}
	children := make([]*child, 0, len(ports))
	for i, port := range ports {
		logFile, err := os.CreateTemp(dir, fmt.Sprintf("serve-%d-*.log", i))
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"AXON_IT_SERVE_HELPER=1",
			"AXON_IT_CONFIG="+cfgPath,
			"AXON_APP_ENV=local",
			"AXON_SERVER_PORT="+fmt.Sprint(port),
			"AXON_REDIS_ADDR="+mr.Addr(),
		)
		cmd.Stdout = logFile
		cmd.Stderr = logFile
		if err := cmd.Start(); err != nil {
			t.Fatalf("start helper %d: %v", i, err)
		}
		c := &child{cmd: cmd, log: logFile, exited: make(chan struct{})}
		go func() {
			c.err = c.cmd.Wait()
			close(c.exited)
		}()
		children = append(children, c)
	}
	cleanup := func() {
		for _, c := range children {
			select {
			case <-c.exited:
			default:
				_ = c.cmd.Process.Kill()
				<-c.exited
			}
			_ = c.log.Close()
		}
	}
	defer cleanup()
	for i, port := range ports {
		waitHTTP(t, children[i].exited, fmt.Sprintf("http://127.0.0.1:%d/healthz", port), children[i].log.Name())
	}
	for _, c := range children {
		if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("SIGTERM helper: %v", err)
		}
	}
	for _, c := range children {
		select {
		case <-c.exited:
			if c.err != nil {
				_ = c.log.Close()
				logs, _ := os.ReadFile(c.log.Name())
				t.Fatalf("SIGTERM drain exited with error: %v\n%s", c.err, logs)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("helper did not exit within 10s after SIGTERM")
		}
	}
}

func TestMultiInstanceRealBrokerAvailability(t *testing.T) {
	nsq := strings.TrimSpace(os.Getenv("AXON_TEST_NSQ_NSQD"))
	if nsq == "" {
		nsq = strings.TrimSpace(os.Getenv("AXON_TEST_NSQD"))
	}
	rocket := strings.TrimSpace(os.Getenv("AXON_TEST_ROCKETMQ_ENDPOINT"))
	rabbit := strings.TrimSpace(os.Getenv("AXON_TEST_RABBITMQ_URL"))
	reason := "start brokers with scripts/broker-integration.sh or set AXON_TEST_RABBITMQ_URL / AXON_TEST_NSQ_NSQD / AXON_TEST_ROCKETMQ_ENDPOINT"
	if nsq == "" && rocket == "" && rabbit == "" {
		t.Skip("real broker integration skipped: broker env not set (" + reason + ")")
	}
	// Real broker assertions live in queue/TestBrokerIntegration* (run via
	// scripts/broker-integration.sh); keep this integration-package marker as
	// an explicit skip so it is never counted as a passed broker roundtrip.
	t.Skip("real broker env detected; assertions run in go test ./queue -run '^TestBrokerIntegration' -v (" + reason + ")")
}

func writeIntegrationConfig(t *testing.T, dir, redisAddr string) string {
	t.Helper()
	locales := filepath.Join(dir, "locales")
	if err := os.MkdirAll(locales, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locales, "en.toml"), []byte("hello = \"Hello\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.toml")
	toml := fmt.Sprintf(`
[app]
name = "it"
env = "local"
key = "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
timezone = "UTC"
[database]
default = "main"
[database.connections.main]
driver = "sqlite"
database = %q
[redis]
addr = %q
[cache]
driver = "memory"
[queue]
driver = "redis"
[cron]
enabled = false
[api_docs]
enabled = false
[i18n]
default = "en"
languages = ["en"]
dir = %q
[jwt]
default = "default"
[jwt.guards.default]
secret = "0123456789abcdef0123456789abcdef"
`, filepath.Join(dir, "app.db"), redisAddr, locales)
	if err := os.WriteFile(cfgPath, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func waitHTTP(t *testing.T, exited <-chan struct{}, url, logPath string) {
	t.Helper()
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			logs, _ := os.ReadFile(logPath)
			t.Fatalf("helper serve exited before %s became ready\n%s", url, logs)
		default:
		}
		resp, err := client.Get(url)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	logs, _ := os.ReadFile(logPath)
	t.Fatalf("%s not ready within 12s\n%s", url, bytes.TrimSpace(logs))
}

func waitCondition(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}
