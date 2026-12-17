//go:build !axon_core && !axon_no_rocketmq && !axon_no_rabbitmq && !axon_no_nsq

package drivers

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/nsqio/go-nsq"
)

// TestNSQUnsupported verifies WithDelay is rejected by the real NSQ driver.
func TestNSQUnsupported(t *testing.T) {
	q := &nsqQueue{}
	err := q.Publish(context.Background(), "t", &Message{Body: []byte("x")}, WithDelay(time.Second))
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("want ErrUnsupported, got %v", err)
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

func TestRocketMQDelayAboveMaximumRejected(t *testing.T) {
	q := &rocketMQQueue{}
	err := q.Publish(context.Background(), "t", &Message{Body: []byte("x")}, WithDelay(24*time.Hour))
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Publish(24h delay) err = %v, want ErrUnsupported", err)
	}
}
