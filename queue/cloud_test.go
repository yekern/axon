//go:build !axon_core && !axon_no_rocketmq && !axon_no_rabbitmq && !axon_no_nsq

package queue

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/nsqio/go-nsq"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// roundTrip verifies a Queue delivers one message to a consumer.
func roundTrip(t *testing.T, q Queue) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan *Message, 1)
	go func() {
		_ = q.Consume(ctx, "t", "g", func(_ context.Context, m *Message) error {
			got <- m
			return nil
		})
	}()
	time.Sleep(50 * time.Millisecond) // let the consumer subscribe

	if err := q.Publish(ctx, "t", &Message{ID: "1", Body: []byte("x")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	select {
	case m := <-got:
		if string(m.Body) != "x" {
			t.Fatalf("body = %q", m.Body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no message received")
	}
}

// Each cloud/standalone driver, configured without an instance, falls back to
// the in-memory mock and still honours the Queue contract.
func TestRocketMQ(t *testing.T) {
	q, err := New(config.QueueConfig{Driver: "rocketmq", RetryMax: 3}, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	roundTrip(t, q)
}

func TestRabbitMQ(t *testing.T) {
	q, err := New(config.QueueConfig{Driver: "rabbitmq", RetryMax: 3}, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	roundTrip(t, q)
}

func TestNSQ(t *testing.T) {
	q, err := New(config.QueueConfig{Driver: "nsq", RetryMax: 3}, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	roundTrip(t, q)
}

// TestNSQUnsupported verifies WithDelay is rejected by the real NSQ driver
// (queue.md: NSQ has no native delay).
func TestNSQUnsupported(t *testing.T) {
	q := &nsqQueue{}
	err := q.Publish(context.Background(), "t", &Message{Body: []byte("x")}, WithDelay(time.Second))
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("want ErrUnsupported, got %v", err)
	}
}

func TestCheckProductionRocketMQCredentialsAndNSQD(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.QueueConfig
		want string
	}{
		{
			name: "rocketmq missing endpoint",
			cfg:  config.QueueConfig{Driver: "rocketmq"},
			want: "endpoint",
		},
		{
			name: "rocketmq whitespace endpoint",
			cfg:  config.QueueConfig{Driver: "rocketmq", RocketMQ: config.RocketMQConfig{Endpoint: "  "}},
			want: "endpoint",
		},
		{
			name: "rocketmq access key only",
			cfg:  config.QueueConfig{Driver: "rocketmq", RocketMQ: config.RocketMQConfig{Endpoint: "127.0.0.1:9876", AccessKey: "ak"}},
			want: "secret_key",
		},
		{
			name: "rocketmq secret key only",
			cfg:  config.QueueConfig{Driver: "rocketmq", RocketMQ: config.RocketMQConfig{Endpoint: "127.0.0.1:9876", SecretKey: "sk"}},
			want: "access_key",
		},
		{
			name: "rocketmq paired credentials",
			cfg:  config.QueueConfig{Driver: "rocketmq", RocketMQ: config.RocketMQConfig{Endpoint: "127.0.0.1:9876", AccessKey: "ak", SecretKey: "sk"}},
		},
		{
			name: "nsq empty list",
			cfg:  config.QueueConfig{Driver: "nsq"},
			want: "nsqd",
		},
		{
			name: "nsq blank address",
			cfg:  config.QueueConfig{Driver: "nsq", NSQ: config.NSQConfig{NSQD: []string{"  "}}},
			want: "nsqd",
		},
		{
			name: "nsq missing port",
			cfg:  config.QueueConfig{Driver: "nsq", NSQ: config.NSQConfig{NSQD: []string{"127.0.0.1"}}},
			want: "nsqd",
		},
		{
			name: "nsq invalid port",
			cfg:  config.QueueConfig{Driver: "nsq", NSQ: config.NSQConfig{NSQD: []string{"127.0.0.1:99999"}}},
			want: "nsqd",
		},
		{
			name: "nsq valid list",
			cfg:  config.QueueConfig{Driver: "nsq", NSQ: config.NSQConfig{NSQD: []string{"127.0.0.1:4150", "127.0.0.1:4151"}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckProduction(tc.cfg, "production")
			if tc.want == "" {
				if err != nil {
					t.Fatalf("CheckProduction() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("CheckProduction() = %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestRocketMQProbeReportsUnverified(t *testing.T) {
	var _ Prober = (*rocketMQQueue)(nil)
	err := (&rocketMQQueue{}).Probe(context.Background())
	if err == nil || !errors.Is(err, ErrProbeUnverified) {
		t.Fatalf("RocketMQ Probe = %v, want ErrProbeUnverified", err)
	}
	if !strings.Contains(err.Error(), "not verified") {
		t.Fatalf("RocketMQ Probe error = %q, want explicit unverified wording", err)
	}
}

func TestNSQProbeNilProducerFailsClosed(t *testing.T) {
	var _ Prober = (*nsqQueue)(nil)
	if err := (&nsqQueue{}).Probe(context.Background()); err == nil {
		t.Fatal("NSQ Probe with nil producer should fail closed")
	}
}

func TestNSQProbeCoversAllConfiguredNSQD(t *testing.T) {
	q := &nsqQueue{
		producers:     []*nsq.Producer{nil, nil},
		producerAddrs: []string{"127.0.0.1:4150", "127.0.0.1:4151"},
	}
	err := q.Probe(context.Background())
	if err == nil {
		t.Fatal("NSQ Probe with unavailable producers should fail")
	}
	for _, addr := range q.producerAddrs {
		if !strings.Contains(err.Error(), addr) {
			t.Fatalf("NSQ Probe error missing %s: %v", addr, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = (&nsqQueue{producers: []*nsq.Producer{nil}, producerAddrs: []string{"nsqd-peer"}}).Probe(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("NSQ Probe canceled context = %v, want context.Canceled", err)
	}
}

func TestRocketMQProbeNameserverMode(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			_ = conn.Close()
		}
		close(done)
	}()
	addr := ln.Addr().String()
	q := &rocketMQQueue{probeMode: RocketMQProbeNameserver, endpoint: addr}
	if err := q.Probe(context.Background()); err != nil {
		t.Fatalf("nameserver probe healthy: %v", err)
	}
	<-done
	if err := (&rocketMQQueue{probeMode: RocketMQProbeNameserver}).Probe(context.Background()); err == nil || !strings.Contains(err.Error(), "endpoint unavailable") {
		t.Fatalf("nameserver probe missing endpoint err = %v", err)
	}
	closed := &rocketMQQueue{probeMode: RocketMQProbeNameserver, endpoint: addr}
	_ = ln.Close()
	if err := closed.Probe(context.Background()); err == nil || !strings.Contains(err.Error(), addr) {
		t.Fatalf("nameserver probe closed listener err = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := closed.Probe(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("nameserver probe canceled context = %v", err)
	}
}

func TestRocketMQProbeModeValidation(t *testing.T) {
	bad := config.QueueConfig{Driver: "rocketmq", RocketMQ: config.RocketMQConfig{Endpoint: "127.0.0.1:9876", ProbeMode: "bogus"}}
	if err := CheckProduction(bad, "production"); err == nil || !strings.Contains(err.Error(), "probe_mode") {
		t.Fatalf("CheckProduction invalid probe_mode = %v", err)
	}
	if _, err := New(bad, nil); err == nil || !strings.Contains(err.Error(), "probe_mode") {
		t.Fatalf("New invalid probe_mode = %v", err)
	}
}

func TestCheckProduction(t *testing.T) {
	// dev: no instance → mock allowed
	if err := CheckProduction(config.QueueConfig{Driver: "rocketmq"}, "dev"); err != nil {
		t.Fatalf("dev should allow the mock: %v", err)
	}
	// production: no instance → error
	for name, cfg := range map[string]config.QueueConfig{
		"rocketmq": {Driver: "rocketmq"},
		"rabbitmq": {Driver: "rabbitmq"},
		"nsq":      {Driver: "nsq"},
	} {
		if err := CheckProduction(cfg, "production"); err == nil {
			t.Errorf("%s: production without instance should error", name)
		}
	}
	// production with an instance → ok
	if err := CheckProduction(config.QueueConfig{Driver: "rocketmq", RocketMQ: config.RocketMQConfig{Endpoint: "x"}}, "production"); err != nil {
		t.Fatalf("production with endpoint should pass: %v", err)
	}
	// redis reuses the framework client; no instance guard
	if err := CheckProduction(config.QueueConfig{Driver: "redis"}, "production"); err != nil {
		t.Fatalf("redis should pass: %v", err)
	}
}

func TestDriverRegistry(t *testing.T) {
	// cloud/standalone drivers, without an instance, fall back to the mock.
	for _, name := range []string{"rocketmq", "rabbitmq", "nsq"} {
		if _, err := New(config.QueueConfig{Driver: name}, nil); err != nil {
			t.Errorf("driver %q: %v", name, err)
		}
	}
	// redis reuses the framework client.
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { client.Close() })
	if _, err := New(config.QueueConfig{Driver: "redis"}, client); err != nil {
		t.Errorf("driver redis: %v", err)
	}
	if _, err := New(config.QueueConfig{Driver: "unknown"}, nil); err == nil {
		t.Fatal("expected error for unknown driver")
	}
}
