//go:build !axon_core && !axon_no_rocketmq && !axon_no_rabbitmq && !axon_no_nsq

package drivers

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// Real broker integration tests are environment-gated. Without the matching
// AXON_TEST_* variable they skip with an explicit reason; a configured but
// unreachable broker fails instead of being reported as a passing mock.
//
//   AXON_TEST_RABBITMQ_URL=amqp://guest:guest@127.0.0.1:5672/
//   AXON_TEST_NSQ_NSQD=127.0.0.1:4150,127.0.0.1:4152
//   AXON_TEST_NSQ_LOOKUPD=127.0.0.1:4161
//   AXON_TEST_ROCKETMQ_ENDPOINT=127.0.0.1:9876
//   AXON_TEST_ROCKETMQ_ACCESS_KEY=... (optional)
//   AXON_TEST_ROCKETMQ_SECRET_KEY=... (optional)
//
// Local compose: scripts/docker-compose.brokers.yml + scripts/broker-integration.sh

var integrationSeq atomic.Uint64

func integrationSuffix() string {
	return fmt.Sprintf("%d_%d", time.Now().UnixNano(), integrationSeq.Add(1))
}

func integrationEnv(name string) string {
	return strings.TrimSpace(os.Getenv(name))
}

func integrationEnvList(name string) []string {
	raw := integrationEnv(name)
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func integrationTCPReachable(addr string) error {
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

func integrationReceive(t *testing.T, ch <-chan *Message, timeout time.Duration) *Message {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(timeout):
		t.Fatalf("no message within %s", timeout)
		return nil
	}
}

func integrationWaitConsume(t *testing.T, done <-chan error, timeout time.Duration) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(timeout):
		t.Fatal("consumer did not stop within timeout")
		return nil
	}
}

func integrationPublishRetry(t *testing.T, q Queue, topic string, msg *Message, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := q.Publish(ctx, topic, msg)
		cancel()
		if err == nil {
			return
		}
		lastErr = err
		if time.Now().After(deadline) {
			t.Fatalf("publish %s failed after %s: %v", topic, timeout, lastErr)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func TestBrokerIntegrationRabbitMQ(t *testing.T) {
	url := integrationEnv("AXON_TEST_RABBITMQ_URL")
	if url == "" {
		t.Skip("real RabbitMQ integration skipped: AXON_TEST_RABBITMQ_URL is not set (run scripts/broker-integration.sh)")
	}
	newQueue := func(t *testing.T, retryMax int) *rabbitMQQueue {
		t.Helper()
		q, err := New(config.QueueConfig{
			Driver: "rabbitmq", RetryMax: retryMax,
			RabbitMQ: config.RabbitMQConfig{URL: url},
		}, nil)
		if err != nil {
			t.Fatalf("RabbitMQ configured via AXON_TEST_RABBITMQ_URL is unreachable/ unusable: %v", err)
		}
		rq, ok := q.(*rabbitMQQueue)
		if !ok {
			t.Fatalf("rabbitmq driver returned %T", q)
		}
		t.Cleanup(func() { _ = rq.Close() })
		return rq
	}

	t.Run("connection_health_and_graceful_close", func(t *testing.T) {
		q := newQueue(t, 1)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := q.Probe(ctx); err != nil {
			cancel()
			t.Fatalf("Probe healthy RabbitMQ: %v", err)
		}
		cancel()
		if err := q.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if err := q.Probe(context.Background()); err == nil {
			t.Fatal("Probe after Close returned healthy")
		}
		if err := q.Close(); err != nil {
			t.Fatalf("second Close: %v", err)
		}
	})

	t.Run("roundtrip_order_headers_and_idempotency", func(t *testing.T) {
		q := newQueue(t, 2)
		topic := "axon_it_rabbit_" + integrationSuffix()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		got := make(chan *Message, 32)
		seen := make(map[string]int)
		var seenMu sync.Mutex
		done := make(chan error, 1)
		go func() {
			done <- q.Consume(ctx, topic, "it", func(_ context.Context, m *Message) error {
				seenMu.Lock()
				seen[m.ID]++
				seenMu.Unlock()
				got <- m
				return nil
			}, WithConcurrency(1))
		}()
		const total = 12
		for i := 0; i < total; i++ {
			msg := &Message{
				ID:      fmt.Sprintf("rabbit-%02d", i),
				Body:    []byte(fmt.Sprintf("body-%02d", i)),
				Headers: map[string]string{"seq": fmt.Sprintf("%d", i)},
			}
			if err := q.Publish(context.Background(), topic, msg); err != nil {
				t.Fatalf("Publish %d: %v", i, err)
			}
		}
		for i := 0; i < total; i++ {
			m := integrationReceive(t, got, 10*time.Second)
			if m.ID != fmt.Sprintf("rabbit-%02d", i) ||
				string(m.Body) != fmt.Sprintf("body-%02d", i) ||
				m.Headers["seq"] != fmt.Sprintf("%d", i) {
				t.Fatalf("message %d = %+v, want ordered rabbit-%02d with headers", i, m, i)
			}
		}
		seenMu.Lock()
		for id, n := range seen {
			if n != 1 {
				t.Fatalf("message %s delivered %d times, want once", id, n)
			}
		}
		seenMu.Unlock()
		cancel()
		if err := integrationWaitConsume(t, done, 10*time.Second); err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume after cancel = %v", err)
		}
	})

	t.Run("reconnect_after_connection_loss", func(t *testing.T) {
		q := newQueue(t, 1)
		q.mu.Lock()
		conn := q.conn
		q.mu.Unlock()
		if conn == nil {
			t.Fatal("rabbitmq connection missing")
		}
		_ = conn.Close()
		topic := "axon_it_rabbit_reconnect_" + integrationSuffix()
		if err := q.Publish(context.Background(), topic, &Message{ID: "after-close", Body: []byte("reconnected")}); err != nil {
			t.Fatalf("Publish after connection loss (should redial): %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		got := make(chan *Message, 1)
		done := make(chan error, 1)
		go func() {
			done <- q.Consume(ctx, topic, "it", func(_ context.Context, m *Message) error {
				got <- m
				return nil
			}, WithConcurrency(1))
		}()
		m := integrationReceive(t, got, 10*time.Second)
		if m.ID != "after-close" || string(m.Body) != "reconnected" {
			t.Fatalf("reconnected message = %+v", m)
		}
		cancel()
		_ = integrationWaitConsume(t, done, 10*time.Second)
	})

	t.Run("retry_then_ack_and_dlq", func(t *testing.T) {
		q := newQueue(t, 2)
		topic := "axon_it_rabbit_retry_" + integrationSuffix()
		dlq := topic + ".dlq"
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		retryOK := make(chan *Message, 1)
		dlqGot := make(chan *Message, 1)
		doneMain := make(chan error, 1)
		doneDLQ := make(chan error, 1)
		go func() {
			doneMain <- q.Consume(ctx, topic, "it", func(_ context.Context, m *Message) error {
				switch m.ID {
				case "retry":
					if m.Attempts == 0 {
						return errors.New("transient")
					}
					retryOK <- m
					return nil
				case "poison":
					return errors.New("always fails")
				default:
					return nil
				}
			}, WithConcurrency(1))
		}()
		go func() {
			doneDLQ <- q.Consume(ctx, dlq, "it-dlq", func(_ context.Context, m *Message) error {
				dlqGot <- m
				return nil
			}, WithConcurrency(1))
		}()
		if err := q.Publish(context.Background(), topic, &Message{ID: "retry", Body: []byte("retry-me")}); err != nil {
			t.Fatalf("Publish retry: %v", err)
		}
		rm := integrationReceive(t, retryOK, 10*time.Second)
		if rm.Attempts < 1 || string(rm.Body) != "retry-me" {
			t.Fatalf("retried message = %+v, want Attempts>=1", rm)
		}
		if err := q.Publish(context.Background(), topic, &Message{ID: "poison", Body: []byte("dlq-me")}); err != nil {
			t.Fatalf("Publish poison: %v", err)
		}
		dm := integrationReceive(t, dlqGot, 10*time.Second)
		if dm.ID != "poison" || string(dm.Body) != "dlq-me" {
			t.Fatalf("DLQ message = %+v, want poison/dlq-me", dm)
		}
		cancel()
		_ = integrationWaitConsume(t, doneMain, 10*time.Second)
		_ = integrationWaitConsume(t, doneDLQ, 10*time.Second)
	})
}

func TestBrokerIntegrationNSQ(t *testing.T) {
	addrs := integrationEnvList("AXON_TEST_NSQ_NSQD")
	if len(addrs) == 0 {
		t.Skip("real NSQ integration skipped: AXON_TEST_NSQ_NSQD is not set (run scripts/broker-integration.sh)")
	}
	for _, addr := range addrs {
		if err := integrationTCPReachable(addr); err != nil {
			t.Fatalf("NSQ nsqd configured via AXON_TEST_NSQ_NSQD is unreachable (%s): %v", addr, err)
		}
	}
	lookupd := integrationEnvList("AXON_TEST_NSQ_LOOKUPD")
	newQueue := func(t *testing.T, retryMax int, nsqd []string) *nsqQueue {
		t.Helper()
		q, err := New(config.QueueConfig{
			Driver: "nsq", RetryMax: retryMax,
			NSQ: config.NSQConfig{NSQD: nsqd, Lookupd: lookupd},
		}, nil)
		if err != nil {
			t.Fatalf("NSQ New: %v", err)
		}
		nq, ok := q.(*nsqQueue)
		if !ok {
			t.Fatalf("nsq driver returned %T", q)
		}
		t.Cleanup(func() { _ = nq.Close() })
		return nq
	}

	t.Run("connection_health_roundtrip_and_graceful_close", func(t *testing.T) {
		q := newQueue(t, 2, addrs)
		if err := q.Probe(context.Background()); err != nil {
			t.Fatalf("Probe healthy NSQ: %v", err)
		}
		topic := "axon_it_nsq_basic_" + integrationSuffix()
		ctx, cancel := context.WithCancel(context.Background())
		got := make(chan *Message, 1)
		done := make(chan error, 1)
		go func() {
			done <- q.Consume(ctx, topic, "it", func(_ context.Context, m *Message) error {
				got <- m
				return nil
			}, WithConcurrency(1))
		}()
		time.Sleep(300 * time.Millisecond)
		msg := &Message{ID: "nsq-1", Body: []byte("hello"), Headers: map[string]string{"source": "it"}}
		if err := q.Publish(context.Background(), topic, msg); err != nil {
			t.Fatalf("Publish: %v", err)
		}
		m := integrationReceive(t, got, 10*time.Second)
		if m.ID != "nsq-1" || string(m.Body) != "hello" || m.Headers["source"] != "it" {
			t.Fatalf("NSQ message = %+v", m)
		}
		cancel()
		if err := integrationWaitConsume(t, done, 10*time.Second); err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume after cancel = %v", err)
		}
		if err := q.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if err := q.Probe(context.Background()); err == nil {
			t.Fatal("Probe after Close returned healthy")
		}
	})

	t.Run("order_and_idempotency", func(t *testing.T) {
		q := newQueue(t, 2, addrs[:1])
		topic := "axon_it_nsq_order_" + integrationSuffix()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		got := make(chan *Message, 32)
		done := make(chan error, 1)
		go func() {
			done <- q.Consume(ctx, topic, "order", func(_ context.Context, m *Message) error {
				got <- m
				return nil
			}, WithConcurrency(1))
		}()
		time.Sleep(300 * time.Millisecond)
		for i := 0; i < 12; i++ {
			if err := q.Publish(context.Background(), topic, &Message{ID: fmt.Sprintf("nsq-%02d", i), Body: []byte(fmt.Sprintf("b-%02d", i))}); err != nil {
				t.Fatalf("Publish %d: %v", i, err)
			}
		}
		for i := 0; i < 12; i++ {
			m := integrationReceive(t, got, 10*time.Second)
			if m.ID != fmt.Sprintf("nsq-%02d", i) || string(m.Body) != fmt.Sprintf("b-%02d", i) {
				t.Fatalf("NSQ order message %d = %+v", i, m)
			}
		}
		cancel()
		_ = integrationWaitConsume(t, done, 10*time.Second)
	})

	t.Run("retry_then_ack_and_dlq", func(t *testing.T) {
		q := newQueue(t, 2, addrs)
		topic := "axon_it_nsq_retry_" + integrationSuffix()
		dlq := topic + ".dlq"
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		retryOK := make(chan *Message, 1)
		dlqGot := make(chan *Message, 1)
		doneMain := make(chan error, 1)
		doneDLQ := make(chan error, 1)
		go func() {
			doneMain <- q.Consume(ctx, topic, "it", func(_ context.Context, m *Message) error {
				switch m.ID {
				case "retry":
					if m.Attempts == 0 {
						return errors.New("transient")
					}
					retryOK <- m
					return nil
				case "poison":
					return errors.New("always fails")
				default:
					return nil
				}
			}, WithConcurrency(1))
		}()
		go func() {
			doneDLQ <- q.Consume(ctx, dlq, "it-dlq", func(_ context.Context, m *Message) error {
				dlqGot <- m
				return nil
			}, WithConcurrency(1))
		}()
		time.Sleep(300 * time.Millisecond)
		if err := q.Publish(context.Background(), topic, &Message{ID: "retry", Body: []byte("nsq-retry")}); err != nil {
			t.Fatalf("Publish retry: %v", err)
		}
		rm := integrationReceive(t, retryOK, 15*time.Second)
		if rm.Attempts < 1 {
			t.Fatalf("NSQ retried message attempts = %d, want >=1", rm.Attempts)
		}
		if err := q.Publish(context.Background(), topic, &Message{ID: "poison", Body: []byte("nsq-dlq")}); err != nil {
			t.Fatalf("Publish poison: %v", err)
		}
		dm := integrationReceive(t, dlqGot, 15*time.Second)
		if dm.ID != "poison" || string(dm.Body) != "nsq-dlq" {
			t.Fatalf("NSQ DLQ message = %+v", dm)
		}
		cancel()
		_ = integrationWaitConsume(t, doneMain, 10*time.Second)
		_ = integrationWaitConsume(t, doneDLQ, 10*time.Second)
	})

	t.Run("multi_nsqd_failover", func(t *testing.T) {
		if len(addrs) < 2 {
			t.Skipf("NSQ multi-nsqd failover skipped: AXON_TEST_NSQ_NSQD must list at least 2 real nsqd addresses, got %d", len(addrs))
		}
		// Publish through an unreachable first address + live nsqd, and after
		// stopping the local producer for the first real nsqd; publishes must
		// fall back to another configured nsqd while consumption uses the real
		// nsqd list.
		qPub := newQueue(t, 2, []string{"127.0.0.1:1", addrs[0], addrs[1]})
		qPub.producers[0].Stop() // unreachable simulated nsqd
		qPub.producers[1].Stop() // simulate first real nsqd going down locally
		qCons := newQueue(t, 2, addrs[:2])
		topic := "axon_it_nsq_failover_" + integrationSuffix()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		got := make(chan *Message, 2)
		done := make(chan error, 1)
		go func() {
			done <- qCons.Consume(ctx, topic, "failover", func(_ context.Context, m *Message) error {
				got <- m
				return nil
			}, WithConcurrency(1))
		}()
		time.Sleep(300 * time.Millisecond)
		if err := qPub.Publish(context.Background(), topic, &Message{ID: "failover-1", Body: []byte("f1")}); err != nil {
			t.Fatalf("Publish with failed first nsqd: %v", err)
		}
		if err := qPub.Publish(context.Background(), topic, &Message{ID: "failover-2", Body: []byte("f2")}); err != nil {
			t.Fatalf("Publish with failed first nsqd (second): %v", err)
		}
		seen := map[string]bool{}
		for i := 0; i < 2; i++ {
			m := integrationReceive(t, got, 15*time.Second)
			seen[m.ID] = true
		}
		if !seen["failover-1"] || !seen["failover-2"] {
			t.Fatalf("failover messages not received: %v", seen)
		}
		cancel()
		_ = integrationWaitConsume(t, done, 10*time.Second)
	})
}

const rocketIntegrationWarmupID = "__axon_it_warmup__"

// rocketWarmupTopic creates the topic and route before a consumer starts. The
// RocketMQ Go SDK discovers routes/topics lazily; warming up the topic gives
// the test a deterministic subscription instead of relying on broker-side
// auto-create racing the consumer's initial route query.
func rocketWarmupTopic(t *testing.T, q *rocketMQQueue, topic string) {
	t.Helper()
	integrationPublishRetry(t, q, topic, &Message{ID: rocketIntegrationWarmupID, Body: []byte("warmup")}, 20*time.Second)
	time.Sleep(500 * time.Millisecond)
}

func rocketFilterWarmup(h Handler) Handler {
	return func(ctx context.Context, m *Message) error {
		if m.ID == rocketIntegrationWarmupID {
			return nil
		}
		return h(ctx, m)
	}
}

func TestBrokerIntegrationRocketMQ(t *testing.T) {
	endpoint := integrationEnv("AXON_TEST_ROCKETMQ_ENDPOINT")
	if endpoint == "" {
		t.Skip("real RocketMQ integration skipped: AXON_TEST_ROCKETMQ_ENDPOINT is not set (run scripts/broker-integration.sh)")
	}
	if err := integrationTCPReachable(endpoint); err != nil {
		t.Fatalf("RocketMQ nameserver configured via AXON_TEST_ROCKETMQ_ENDPOINT is unreachable (%s): %v", endpoint, err)
	}
	accessKey := integrationEnv("AXON_TEST_ROCKETMQ_ACCESS_KEY")
	secretKey := integrationEnv("AXON_TEST_ROCKETMQ_SECRET_KEY")
	newQueue := func(t *testing.T, retryMax int) *rocketMQQueue {
		t.Helper()
		suffix := integrationSuffix()
		q, err := New(config.QueueConfig{
			Driver: "rocketmq", RetryMax: retryMax,
			RocketMQ: config.RocketMQConfig{
				Endpoint: endpoint, AccessKey: accessKey, SecretKey: secretKey,
				ProducerGroup: "axon_it_p_" + suffix, ConsumerGroup: "axon_it_c_" + suffix,
			},
		}, nil)
		if err != nil {
			t.Fatalf("RocketMQ configured via AXON_TEST_ROCKETMQ_ENDPOINT is unreachable/ unusable: %v", err)
		}
		rq, ok := q.(*rocketMQQueue)
		if !ok {
			t.Fatalf("rocketmq driver returned %T", q)
		}
		t.Cleanup(func() { _ = rq.Close() })
		return rq
	}

	t.Run("probe_graceful_close_and_recreation", func(t *testing.T) {
		q := newQueue(t, 1)
		if err := q.Probe(context.Background()); !errors.Is(err, ErrProbeUnverified) {
			t.Fatalf("RocketMQ Probe = %v, want ErrProbeUnverified even against real broker", err)
		}
		if err := q.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		// New client instance after shutdown verifies reconnect by recreation
		// (the SDK owns internal reconnect loops).
		q2 := newQueue(t, 1)
		topic := "axon_it_rocket_recreate_" + integrationSuffix()
		rocketWarmupTopic(t, q2, topic)
		ctx, cancel := context.WithCancel(context.Background())
		got := make(chan *Message, 1)
		done := make(chan error, 1)
		go func() {
			done <- q2.Consume(ctx, topic, q2.consumerGroup, rocketFilterWarmup(func(_ context.Context, m *Message) error {
				got <- m
				return nil
			}), WithConcurrency(1))
		}()
		time.Sleep(2 * time.Second)
		integrationPublishRetry(t, q2, topic, &Message{ID: "recreate", Body: []byte("ok")}, 20*time.Second)
		m := integrationReceive(t, got, 20*time.Second)
		if m.ID != "recreate" || string(m.Body) != "ok" {
			t.Fatalf("recreated RocketMQ message = %+v", m)
		}
		cancel()
		_ = integrationWaitConsume(t, done, 15*time.Second)
	})

	t.Run("roundtrip_batch_headers_and_idempotency", func(t *testing.T) {
		q := newQueue(t, 2)
		topic := "axon_it_rocket_batch_" + integrationSuffix()
		rocketWarmupTopic(t, q, topic)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		got := make(chan *Message, 32)
		done := make(chan error, 1)
		go func() {
			done <- q.Consume(ctx, topic, q.consumerGroup, rocketFilterWarmup(func(_ context.Context, m *Message) error {
				got <- m
				return nil
			}), WithConcurrency(2))
		}()
		time.Sleep(2 * time.Second)
		const total = 12
		for i := 0; i < total; i++ {
			msg := &Message{
				ID:      fmt.Sprintf("rocket-%02d", i),
				Body:    []byte(fmt.Sprintf("rb-%02d", i)),
				Headers: map[string]string{"seq": fmt.Sprintf("%d", i)},
			}
			integrationPublishRetry(t, q, topic, msg, 20*time.Second)
		}
		seen := make(map[string]int)
		for i := 0; i < total; i++ {
			m := integrationReceive(t, got, 25*time.Second)
			seen[m.ID]++
			if m.Headers["seq"] == "" {
				t.Fatalf("RocketMQ message %+v missing header seq", m)
			}
		}
		for i := 0; i < total; i++ {
			id := fmt.Sprintf("rocket-%02d", i)
			if seen[id] != 1 {
				t.Fatalf("RocketMQ %s delivered %d times, want once (all=%v)", id, seen[id], seen)
			}
		}
		cancel()
		_ = integrationWaitConsume(t, done, 15*time.Second)
	})

	t.Run("retry_then_ack", func(t *testing.T) {
		q := newQueue(t, 2)
		topic := "axon_it_rocket_retry_" + integrationSuffix()
		rocketWarmupTopic(t, q, topic)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		retryOK := make(chan *Message, 1)
		done := make(chan error, 1)
		go func() {
			done <- q.Consume(ctx, topic, q.consumerGroup, rocketFilterWarmup(func(_ context.Context, m *Message) error {
				if m.Attempts == 0 {
					return errors.New("transient")
				}
				retryOK <- m
				return nil
			}), WithConcurrency(1))
		}()
		time.Sleep(2 * time.Second)
		integrationPublishRetry(t, q, topic, &Message{ID: "retry", Body: []byte("rocket-retry")}, 20*time.Second)
		// RocketMQ schedules ConsumeRetryLater with the broker retry delay
		// ladder; allow up to 45s for the redelivery.
		rm := integrationReceive(t, retryOK, 45*time.Second)
		if rm.ID != "retry" || rm.Attempts < 1 || string(rm.Body) != "rocket-retry" {
			t.Fatalf("RocketMQ retried message = %+v", rm)
		}
		cancel()
		_ = integrationWaitConsume(t, done, 15*time.Second)
	})

	t.Run("dlq_on_immediate_retry_exhaustion", func(t *testing.T) {
		q := newQueue(t, 1) // retry_max=1 -> first failure dead-letters immediately
		topic := "axon_it_rocket_dlq_" + integrationSuffix()
		dlq := rocketMQDLQTopic(topic)
		rocketWarmupTopic(t, q, topic)
		rocketWarmupTopic(t, q, dlq)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		dlqGot := make(chan *Message, 1)
		doneMain := make(chan error, 1)
		doneDLQ := make(chan error, 1)
		go func() {
			doneMain <- q.Consume(ctx, topic, q.consumerGroup, rocketFilterWarmup(func(_ context.Context, _ *Message) error {
				return errors.New("always fails")
			}), WithConcurrency(1))
		}()
		go func() {
			doneDLQ <- q.Consume(ctx, dlq, q.consumerGroup+"-dlq", rocketFilterWarmup(func(_ context.Context, m *Message) error {
				dlqGot <- m
				return nil
			}), WithConcurrency(1))
		}()
		time.Sleep(2 * time.Second)
		integrationPublishRetry(t, q, topic, &Message{ID: "poison", Body: []byte("rocket-dlq")}, 20*time.Second)
		dm := integrationReceive(t, dlqGot, 25*time.Second)
		if dm.ID != "poison" || string(dm.Body) != "rocket-dlq" {
			t.Fatalf("RocketMQ DLQ message = %+v", dm)
		}
		cancel()
		_ = integrationWaitConsume(t, doneMain, 15*time.Second)
		_ = integrationWaitConsume(t, doneDLQ, 15*time.Second)
	})
}

// New is a drivers-package test helper mapping a config to the optional driver
// implementation without importing the public queue facade.
func New(cfg config.QueueConfig, _ *goredis.Client) (Queue, error) {
	switch cfg.Driver {
	case "rocketmq":
		return rocketmqDriver{}.Open(cfg, nil)
	case "rabbitmq":
		return rabbitmqDriver{}.Open(cfg, nil)
	case "nsq":
		return nsqDriver{}.Open(cfg, nil)
	default:
		return nil, fmt.Errorf("queue: unsupported driver %q", cfg.Driver)
	}
}
