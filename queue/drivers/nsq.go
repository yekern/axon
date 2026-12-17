//go:build (!axon_core && !axon_no_nsq) || axon_nsq

package drivers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsqio/go-nsq"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/queue/internal/consumers"
)

// nsqEnvelopePrefix marks a framework-wrapped NSQ body carrying Message
// metadata (headers/trace context) alongside the raw application body. Bodies
// without the prefix are treated as raw application payloads (foreign producers).
var nsqEnvelopePrefix = []byte("\x00AXON-NSQ-1\x00")

type nsqEnvelope struct {
	Body      []byte            `json:"body"`
	Headers   map[string]string `json:"headers,omitempty"`
	ID        string            `json:"id,omitempty"`
	Timestamp time.Time         `json:"ts,omitempty"`
}

// nsqQueue drives NSQ (topic + channel, group = channel). NSQ has no native
// delay in this client's contract, so WithDelay returns ErrUnsupported.
type nsqQueue struct {
	// producers gives one lazy go-nsq producer per configured nsqd so a
	// single nsqd failure does not strand publishing. Publish rotates through
	// them and falls back to the next address on error.
	producers     []*nsq.Producer
	producerAddrs []string
	producerNext  atomic.Uint64
	cfg           *nsq.Config
	nsqd          []string
	lookupd       []string
	retryMax      int
	consumers     *consumers.Registry
}

func newNSQ(cfg config.QueueConfig) (*nsqQueue, error) {
	if len(cfg.NSQ.NSQD) == 0 {
		return nil, errors.New("queue: nsq requires at least one nsqd address")
	}
	nsqCfg := nsq.NewConfig()
	// Leave broker MaxAttempts unlimited: framework Process controls the retry
	// budget and dead-lettering. A broker-side cap would silently discard a
	// message when dead-letter publishing fails after the retry budget.
	nsqCfg.MaxAttempts = 0
	// Keep framework retries quick and bounded: go-nsq's default requeue delay
	// is 90s per attempt, which makes retry_max/requeue semantics impractical.
	nsqCfg.DefaultRequeueDelay = time.Second
	nsqCfg.MaxRequeueDelay = 30 * time.Second
	// Each producer is lazy-connected to one nsqd; the consumer connects to
	// every configured nsqd/lookupd for failover.
	q := &nsqQueue{
		cfg:       nsqCfg,
		nsqd:      cfg.NSQ.NSQD,
		lookupd:   cfg.NSQ.Lookupd,
		retryMax:  cfg.RetryMax,
		consumers: consumers.New(),
	}
	for _, addr := range cfg.NSQ.NSQD {
		cfgCopy := *nsqCfg
		p, err := nsq.NewProducer(addr, &cfgCopy)
		if err != nil {
			q.Close()
			return nil, fmt.Errorf("queue: nsq producer %s: %w", addr, err)
		}
		q.producers = append(q.producers, p)
		q.producerAddrs = append(q.producerAddrs, addr)
	}
	if len(q.producers) == 0 {
		return nil, errors.New("queue: nsq requires at least one nsqd address")
	}
	return q, nil
}

// nsqDriver registers the NSQ backend; without an nsqd it falls back to the
// in-memory mock.
type nsqDriver struct{}

func (nsqDriver) Name() string { return "nsq" }
func (nsqDriver) Open(cfg config.QueueConfig, _ *goredis.Client) (Queue, error) {
	if len(cfg.NSQ.NSQD) == 0 {
		return nil, ErrNoInstance // no instance → caller maps to memory mock
	}
	return newNSQ(cfg)
}

func (q *nsqQueue) Publish(ctx context.Context, topic string, msg *Message, opts ...PublishOption) error {
	o := resolvePublishOptions(opts)
	if o.Delay > 0 {
		return ErrUnsupported
	}
	if msg == nil {
		return errors.New("queue: nsq publish with nil message")
	}
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}
	return q.publishMessage(topic, msg)
}

func (q *nsqQueue) publishMessage(topic string, msg *Message) error {
	if len(q.producers) == 0 {
		return errors.New("queue: nsq producer unavailable")
	}
	body := msg.Body
	if len(msg.Headers) > 0 || msg.ID != "" || !msg.Timestamp.IsZero() {
		encoded, err := json.Marshal(nsqEnvelope{Body: msg.Body, Headers: msg.Headers, ID: msg.ID, Timestamp: msg.Timestamp})
		if err != nil {
			return fmt.Errorf("queue: nsq marshal envelope: %w", err)
		}
		body = append(append([]byte(nil), nsqEnvelopePrefix...), encoded...)
	}
	start := int(q.producerNext.Add(1)-1) % len(q.producers)
	var errs []error
	for i := range q.producers {
		idx := (start + i) % len(q.producers)
		p := q.producers[idx]
		if p == nil {
			continue
		}
		if err := p.Publish(topic, body); err == nil {
			return nil
		} else {
			addr := ""
			if idx < len(q.producerAddrs) {
				addr = q.producerAddrs[idx]
			}
			errs = append(errs, fmt.Errorf("%s: %w", addr, err))
		}
	}
	if len(errs) == 0 {
		return errors.New("queue: nsq producer unavailable")
	}
	return fmt.Errorf("queue: nsq publish failed across nsqd %s: %w", strings.Join(q.producerAddrs, ","), errors.Join(errs...))
}

func decodeNSQMessage(m *nsq.Message) *Message {
	attempts := int(m.Attempts) - 1 // nsq starts at 1; framework counts prior failures
	if attempts < 0 {
		attempts = 0
	}
	msg := &Message{ID: string(m.ID[:]), Body: m.Body, Timestamp: time.Unix(0, m.Timestamp), Attempts: attempts}
	if bytes.HasPrefix(m.Body, nsqEnvelopePrefix) {
		var env nsqEnvelope
		if err := json.Unmarshal(m.Body[len(nsqEnvelopePrefix):], &env); err == nil {
			msg.Body = env.Body
			msg.Headers = env.Headers
			if env.ID != "" {
				msg.ID = env.ID
			}
			if !env.Timestamp.IsZero() {
				msg.Timestamp = env.Timestamp
			}
		}
	}
	return msg
}

func (q *nsqQueue) Consume(ctx context.Context, topic, group string, handler Handler, opts ...ConsumeOption) error {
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
		group = "default"
	}
	o := resolveConsumeOptions(opts)
	if o.Concurrency < 1 {
		o.Concurrency = 1
	}
	consumerCfg := *q.cfg
	// go-nsq redistributes MaxInFlight across connections and gives a
	// connection RDY 0 when MaxInFlight < connection count; keep at least one
	// slot per configured nsqd so a message on any nsqd is delivered.
	maxInFlight := o.Concurrency
	if len(q.nsqd) > maxInFlight {
		maxInFlight = len(q.nsqd)
	}
	consumerCfg.MaxInFlight = maxInFlight
	c, err := nsq.NewConsumer(topic, group, &consumerCfg)
	if err != nil {
		return fmt.Errorf("queue: nsq consumer: %w", err)
	}
	defer c.Stop()

	nsqHandler := nsq.HandlerFunc(func(m *nsq.Message) error {
		// Disable go-nsq auto responses so Retry uses RequeueWithoutBackoff.
		// go-nsq's automatic error requeue triggers a consumer-wide backoff
		// and resumes only one random connection, which can strand a retried
		// message behind a multi-nsqd consumer's other idle connection.
		m.DisableAutoResponse()
		msg := decodeNSQMessage(m)
		outcome, _ := Process(ctx, msg, handler, q.retryMax)
		switch outcome {
		case Ack:
			m.Finish()
		case Retry:
			m.RequeueWithoutBackoff(time.Second)
		case DeadLetter:
			if err := q.publishMessage(topic+".dlq", msg); err != nil {
				// Could not persist the dead letter: requeue the original.
				m.RequeueWithoutBackoff(time.Second)
				return nil
			}
			m.Finish()
		default:
			m.Finish()
		}
		return nil
	})
	c.AddConcurrentHandlers(nsqHandler, o.Concurrency)

	if len(q.lookupd) > 0 {
		if err := c.ConnectToNSQLookupds(q.lookupd); err != nil {
			return fmt.Errorf("queue: nsq lookupd connect: %w", err)
		}
	} else if err := c.ConnectToNSQDs(q.nsqd); err != nil {
		return fmt.Errorf("queue: nsq connect: %w", err)
	}

	<-ctx.Done()
	// Stop() returns before in-flight handlers finish; wait for StopChan so
	// Consume does not return while a handler still uses shared resources.
	c.Stop()
	<-c.StopChan
	return ctx.Err()
}

func (q *nsqQueue) Close() error {
	if q == nil {
		return nil
	}
	var errs []error
	if q.consumers != nil {
		if err := q.consumers.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, p := range q.producers {
		if p != nil {
			p.Stop()
		}
	}
	return errors.Join(errs...)
}

// Probe verifies producer connectivity (connect + Nop write boundary) for
// every configured nsqd. It does not verify consumers, lookupd discovery,
// batch ack semantics or cross-host failover; the NSQ driver remains
// experimental and requires independent production acceptance.
func (q *nsqQueue) Probe(ctx context.Context) error {
	if q == nil || len(q.producers) == 0 {
		return errors.New("queue: nsq producer unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var errs []error
	for i, p := range q.producers {
		addr := ""
		if i < len(q.producerAddrs) {
			addr = q.producerAddrs[i]
		} else if i < len(q.nsqd) {
			addr = q.nsqd[i]
		}
		if p == nil {
			errs = append(errs, fmt.Errorf("nsqd %s: producer unavailable", addr))
			continue
		}
		if err := pingNSQProducer(ctx, p); err != nil {
			if addr != "" {
				errs = append(errs, fmt.Errorf("nsqd %s: %w", addr, err))
			} else {
				errs = append(errs, err)
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("queue: nsq producer ping failed for configured nsqd: %w", errors.Join(errs...))
	}
	return nil
}

func pingNSQProducer(ctx context.Context, p *nsq.Producer) error {
	done := make(chan error, 1)
	go func() { done <- p.Ping() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
