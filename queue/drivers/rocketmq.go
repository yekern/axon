//go:build (!axon_core && !axon_no_rocketmq) || axon_rocketmq

package drivers

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/apache/rocketmq-client-go/v2"
	"github.com/apache/rocketmq-client-go/v2/consumer"
	"github.com/apache/rocketmq-client-go/v2/primitive"
	"github.com/apache/rocketmq-client-go/v2/producer"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/queue/internal/consumers"
)

// rocketMQQueue drives Apache RocketMQ (topic + tag, group = consumer group).
type rocketMQQueue struct {
	producer      rocketmq.Producer
	endpoint      string
	producerGroup string
	consumerGroup string
	accessKey     string
	secretKey     string
	retryMax      int
	probeMode     string
	closeOnce     sync.Once
	closeErr      error
	consumers     *consumers.Registry
}

func newRocketMQ(cfg config.QueueConfig) (*rocketMQQueue, error) {
	if err := validateRocketMQProbeMode(cfg.RocketMQ.ProbeMode); err != nil {
		return nil, err
	}
	producerOpts := []producer.Option{
		producer.WithNameServer(primitive.NamesrvAddr{cfg.RocketMQ.Endpoint}),
		producer.WithGroupName(cfg.RocketMQ.ProducerGroup),
		producer.WithRetry(cfg.RetryMax),
	}
	if cfg.RocketMQ.AccessKey != "" || cfg.RocketMQ.SecretKey != "" {
		producerOpts = append(producerOpts, producer.WithCredentials(primitive.Credentials{
			AccessKey: cfg.RocketMQ.AccessKey,
			SecretKey: cfg.RocketMQ.SecretKey,
		}))
	}
	p, err := rocketmq.NewProducer(producerOpts...)
	if err != nil {
		return nil, fmt.Errorf("queue: rocketmq producer: %w", err)
	}
	if err := p.Start(); err != nil {
		_ = p.Shutdown()
		return nil, fmt.Errorf("queue: rocketmq producer start: %w", err)
	}
	return &rocketMQQueue{
		producer:      p,
		endpoint:      cfg.RocketMQ.Endpoint,
		producerGroup: cfg.RocketMQ.ProducerGroup,
		consumerGroup: cfg.RocketMQ.ConsumerGroup,
		accessKey:     cfg.RocketMQ.AccessKey,
		secretKey:     cfg.RocketMQ.SecretKey,
		retryMax:      cfg.RetryMax,
		probeMode:     normalizeRocketMQProbeMode(cfg.RocketMQ.ProbeMode),
		consumers:     consumers.New(),
	}, nil
}

// rocketmqDriver registers the RocketMQ backend; without an endpoint it falls
// back to the in-memory mock.
type rocketmqDriver struct{}

func (rocketmqDriver) Name() string { return "rocketmq" }
func (rocketmqDriver) Open(cfg config.QueueConfig, _ *goredis.Client) (Queue, error) {
	if err := validateRocketMQProbeMode(cfg.RocketMQ.ProbeMode); err != nil {
		return nil, err
	}
	if cfg.RocketMQ.Endpoint == "" {
		return nil, ErrNoInstance // no instance → caller maps to memory mock
	}
	return newRocketMQ(cfg)
}

func (q *rocketMQQueue) Publish(ctx context.Context, topic string, msg *Message, opts ...PublishOption) error {
	if msg == nil {
		return errors.New("queue: rocketmq publish with nil message")
	}
	o := resolvePublishOptions(opts)
	pm := primitive.NewMessage(topic, msg.Body)
	if o.Tag != "" {
		pm = pm.WithTag(o.Tag)
	}
	if o.Delay > 0 {
		if o.Delay > rocketMQDelayLevels[len(rocketMQDelayLevels)-1] {
			return fmt.Errorf("%w: rocketmq delay %s exceeds maximum %s", ErrUnsupported, o.Delay, rocketMQDelayLevels[len(rocketMQDelayLevels)-1])
		}
		pm = pm.WithDelayTimeLevel(rocketMQDelayLevel(o.Delay))
	}
	if msg.ID != "" {
		pm = pm.WithKeys([]string{msg.ID})
	}
	for k, v := range msg.Headers {
		pm.WithProperty(k, v)
	}
	_, err := q.producer.SendSync(ctx, pm)
	return err
}

func (q *rocketMQQueue) Consume(ctx context.Context, topic, group string, handler Handler, opts ...ConsumeOption) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, finish, err := q.consumers.Start(ctx)
	if err != nil {
		return err
	}
	defer finish()
	ctx = runCtx
	if group == "" {
		group = q.consumerGroup
	}
	o := resolveConsumeOptions(opts)
	if o.Concurrency < 1 {
		o.Concurrency = 1
	}
	maxReconsume := q.retryMax
	if maxReconsume < 0 {
		maxReconsume = 0
	}
	consumerOpts := []consumer.Option{
		consumer.WithGroupName(group),
		consumer.WithNameServer(primitive.NamesrvAddr{q.endpoint}),
		consumer.WithMaxReconsumeTimes(int32(maxReconsume)),
		consumer.WithConsumeGoroutineNums(o.Concurrency),
		// New consumer groups should not silently skip messages published while
		// the topic route/rebalance is still being discovered.
		consumer.WithConsumeFromWhere(consumer.ConsumeFromFirstOffset),
	}
	if q.accessKey != "" || q.secretKey != "" {
		consumerOpts = append(consumerOpts, consumer.WithCredentials(primitive.Credentials{
			AccessKey: q.accessKey,
			SecretKey: q.secretKey,
		}))
	}
	c, err := rocketmq.NewPushConsumer(consumerOpts...)
	if err != nil {
		return fmt.Errorf("queue: rocketmq consumer: %w", err)
	}
	var shutdownOnce sync.Once
	shutdown := func() { shutdownOnce.Do(func() { _ = c.Shutdown() }) }
	defer shutdown()

	var inflight sync.WaitGroup
	var stateMu sync.Mutex
	stopping := false

	if err := c.Subscribe(topic, consumer.MessageSelector{}, func(_ context.Context, msgs ...*primitive.MessageExt) (consumer.ConsumeResult, error) {
		// The SDK passes a background context; use the outer Consume context so
		// handlers observe cancellation/deadlines. Track callbacks so Consume
		// does not return before in-flight handlers finish.
		stateMu.Lock()
		if stopping {
			stateMu.Unlock()
			return consumer.ConsumeRetryLater, nil
		}
		inflight.Add(1)
		stateMu.Unlock()
		defer inflight.Done()
		for _, m := range msgs {
			id := ""
			if keys := strings.Fields(m.GetKeys()); len(keys) > 0 {
				id = strings.TrimSpace(keys[0])
			}
			if id == "" {
				id = m.MsgId
			}
			msg := &Message{
				ID:        id,
				Body:      m.Body,
				Headers:   m.GetProperties(),
				Timestamp: time.Now(),
				Attempts:  int(m.ReconsumeTimes),
			}
			outcome, _ := Process(ctx, msg, handler, q.retryMax)
			switch outcome {
			case Ack:
				// consumed
			case Retry:
				return consumer.ConsumeRetryLater, nil
			case DeadLetter:
				if err := q.Publish(ctx, rocketMQDLQTopic(topic), msg); err != nil {
					// Failed to persist the dead letter: let the broker redeliver.
					return consumer.ConsumeRetryLater, err
				}
			}
		}
		return consumer.ConsumeSuccess, nil
	}); err != nil {
		return fmt.Errorf("queue: rocketmq subscribe: %w", err)
	}
	if err := c.Start(); err != nil {
		return fmt.Errorf("queue: rocketmq consumer start: %w", err)
	}
	// The RocketMQ Go SDK waits for its 20s rebalance ticker (and 30s heartbeat
	// ticker) before a new subscription begins pulling. Trigger a few bounded
	// early rebalances after Start so pre-created topics begin consuming
	// promptly; the SDK's normal timers continue afterwards.
	rebalanceStop := make(chan struct{})
	var rebalanceWG sync.WaitGroup
	if rb, ok := c.(interface{ Rebalance() }); ok {
		rebalanceWG.Add(1)
		go func() {
			defer rebalanceWG.Done()
			for _, delay := range []time.Duration{100 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second} {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-rebalanceStop:
					timer.Stop()
					return
				case <-timer.C:
					rb.Rebalance()
				}
			}
		}()
	}

	<-ctx.Done()
	close(rebalanceStop)
	rebalanceWG.Wait()
	stateMu.Lock()
	stopping = true
	stateMu.Unlock()
	shutdown()
	inflight.Wait()
	return ctx.Err()
}

// rocketMQDLQTopic derives a RocketMQ-legal dead-letter topic name. RocketMQ
// topic names only allow [a-zA-Z0-9_-] (plus '%' and '|' for system topics),
// so the generic "<topic>.dlq" convention cannot be published to RocketMQ.
func rocketMQDLQTopic(topic string) string {
	return topic + "_dlq"
}

func (q *rocketMQQueue) Close() error {
	if q == nil {
		return nil
	}
	q.closeOnce.Do(func() {
		var errs []error
		if q.consumers != nil {
			if err := q.consumers.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if q.producer != nil {
			if err := q.producer.Shutdown(); err != nil {
				errs = append(errs, err)
			}
		}
		q.closeErr = errors.Join(errs...)
	})
	return q.closeErr
}

// Probe reports that RocketMQ broker health cannot be verified through this
// SDK. Returning an explicit unverified error keeps /readyz fail-closed instead
// of silently reporting a healthy queue when the experimental driver has not
// been validated against a real broker.
func (q *rocketMQQueue) Probe(ctx context.Context) error {
	mode := RocketMQProbeUnverified
	endpoint := ""
	var producer rocketmq.Producer
	if q != nil {
		mode = normalizeRocketMQProbeMode(q.probeMode)
		endpoint = strings.TrimSpace(q.endpoint)
		producer = q.producer
	}
	switch mode {
	case RocketMQProbeUnverified:
		if q == nil || producer == nil {
			return fmt.Errorf("%w: producer unavailable (probe_mode=unverified)", ErrProbeUnverified)
		}
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		return fmt.Errorf("%w: RocketMQ SDK exposes no producer/broker health check; batch ack and broker failover require independent integration acceptance (set queue.rocketmq.probe_mode=nameserver to opt into TCP nameserver reachability only)", ErrProbeUnverified)
	case RocketMQProbeNameserver:
		if endpoint == "" {
			return errors.New("queue: rocketmq nameserver probe: endpoint unavailable")
		}
		if ctx == nil {
			ctx = context.Background()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		dialer := net.Dialer{Timeout: 2 * time.Second}
		conn, err := dialer.DialContext(ctx, "tcp", endpoint)
		if err != nil {
			return fmt.Errorf("queue: rocketmq nameserver probe %s (probe_mode=nameserver, TCP reachability only): %w", endpoint, err)
		}
		_ = conn.Close()
		return nil
	default:
		return fmt.Errorf("queue: rocketmq probe_mode %q is invalid", mode)
	}
}

var _ Prober = (*rocketMQQueue)(nil)

// rocketMQDelayLevels mirrors the broker's default messageDelayLevel ladder
// (1s 5s 10s 30s 1m ... 2h); levels are 1-based.
var rocketMQDelayLevels = []time.Duration{
	time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second,
	time.Minute, 2 * time.Minute, 3 * time.Minute, 4 * time.Minute, 5 * time.Minute,
	6 * time.Minute, 7 * time.Minute, 8 * time.Minute, 9 * time.Minute, 10 * time.Minute,
	20 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour,
}

func rocketMQDelayLevel(d time.Duration) int {
	for i, l := range rocketMQDelayLevels {
		if d <= l {
			return i + 1
		}
	}
	return len(rocketMQDelayLevels)
}
