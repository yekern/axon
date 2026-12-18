package websocket_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"

	ws "github.com/yekern/axon/websocket"
)

func reserveBusAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func newBusClient(addr string) *goredis.Client {
	return goredis.NewClient(&goredis.Options{
		Addr:         addr,
		DialTimeout:  50 * time.Millisecond,
		ReadTimeout:  50 * time.Millisecond,
		WriteTimeout: 50 * time.Millisecond,
		MaxRetries:   0,
	})
}

func waitBusMessage(t *testing.T, received <-chan ws.Message, want string, publish func(ctx context.Context) error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		_ = publish(ctx)
		cancel()
		select {
		case m := <-received:
			if string(m.Data) != want {
				t.Fatalf("received %q, want %q", m.Data, want)
			}
			return
		case <-time.After(25 * time.Millisecond):
		}
	}
	t.Fatalf("timed out waiting for bus message %q", want)
}

func TestRedisBusRetriesSubscribeUntilRedisReady(t *testing.T) {
	addr := reserveBusAddr(t)
	client := newBusClient(addr)
	defer client.Close()

	bus := ws.NewRedisBus(client, "ws:retry-initial")
	received := make(chan ws.Message, 4)
	if err := bus.Subscribe(func(m ws.Message) { received <- m }); err == nil {
		t.Fatal("Subscribe should report failure while Redis is unavailable")
	}
	defer func() { _ = bus.Close() }()

	mr := miniredis.NewMiniRedis()
	if err := mr.StartAddr(addr); err != nil {
		t.Fatalf("start miniredis: %v", err)
	}
	defer mr.Close()

	waitBusMessage(t, received, "after-reconnect", func(ctx context.Context) error {
		return bus.Publish(ctx, ws.Message{Room: "r", Data: []byte("after-reconnect")})
	})
}

func TestRedisBusReconnectsAfterServerRestart(t *testing.T) {
	mr := miniredis.RunT(t)
	client := newBusClient(mr.Addr())
	defer client.Close()

	bus := ws.NewRedisBus(client, "ws:restart")
	received := make(chan ws.Message, 8)
	if err := bus.Subscribe(func(m ws.Message) { received <- m }); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer func() { _ = bus.Close() }()
	waitBusMessage(t, received, "before-restart", func(ctx context.Context) error {
		return bus.Publish(ctx, ws.Message{Room: "r", Data: []byte("before-restart")})
	})

	mr.Close()
	time.Sleep(100 * time.Millisecond)
	if err := mr.Restart(); err != nil {
		t.Fatalf("restart miniredis: %v", err)
	}
	waitBusMessage(t, received, "after-restart", func(ctx context.Context) error {
		return bus.Publish(ctx, ws.Message{Room: "r", Data: []byte("after-restart")})
	})
}

func TestRedisBusCloseReturnsNilWhileSubscribed(t *testing.T) {
	mr := miniredis.RunT(t)
	client := newBusClient(mr.Addr())
	defer client.Close()

	bus := ws.NewRedisBus(client, "ws:close-active")
	if err := bus.Subscribe(func(ws.Message) {}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if err := bus.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := bus.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestRedisBusCloseStopsReconnect(t *testing.T) {
	addr := reserveBusAddr(t)
	client := newBusClient(addr)
	defer client.Close()

	bus := ws.NewRedisBus(client, "ws:close-retry")
	if err := bus.Subscribe(func(ws.Message) {}); err == nil {
		t.Fatal("Subscribe should report failure while Redis is unavailable")
	}

	done := make(chan struct{})
	go func() {
		_ = bus.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not stop the reconnect loop in time")
	}
}
