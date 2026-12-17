package queue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nsqio/go-nsq"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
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

// errRetry signals NSQ to REQ (requeue) the message; nsqd bumps its attempt
// counter, which we surface as Message.Attempts.
var errRetry = errors.New("queue: requeue")

// nsqQueue drives NSQ (topic + channel, group = channel). NSQ has no native
// delay in this client's contract, so WithDelay returns ErrUnsupported.
type nsqQueue struct {
	producer *nsq.Producer
	cfg      *nsq.Config
	nsqd     []string
	lookupd  []string
	retryMax int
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
	// nsq.Producer is 1:1 with a destination nsqd (lazy connect); publish via
	// the first address while the consumer connects to all of them.
	p, err := nsq.NewProducer(cfg.NSQ.NSQD[0], nsqCfg)
	if err != nil {
		return nil, fmt.Errorf("queue: nsq producer: %w", err)
	}
	return &nsqQueue{
		producer: p,
		cfg:      nsqCfg,
		nsqd:     cfg.NSQ.NSQD,
		lookupd:  cfg.NSQ.Lookupd,
		retryMax: cfg.RetryMax,
	}, nil
}

// nsqDriver registers the NSQ backend; without an nsqd it falls back to the
// in-memory mock.
type nsqDriver struct{}

func (nsqDriver) Name() string { return "nsq" }
func (nsqDriver) Open(cfg config.QueueConfig, _ *goredis.Client) (Queue, error) {
	if len(cfg.NSQ.NSQD) == 0 {
		return newMemoryQueue(cfg.RetryMax), nil // no instance → mock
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
	if q.producer == nil {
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
	return q.producer.Publish(topic, body)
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
	if group == "" {
		group = "default"
	}
	o := resolveConsumeOptions(opts)
	if o.Concurrency < 1 {
		o.Concurrency = 1
	}
	consumerCfg := *q.cfg
	consumerCfg.MaxInFlight = o.Concurrency
	c, err := nsq.NewConsumer(topic, group, &consumerCfg)
	if err != nil {
		return fmt.Errorf("queue: nsq consumer: %w", err)
	}
	defer c.Stop()

	c.AddHandler(nsq.HandlerFunc(func(m *nsq.Message) error {
		msg := decodeNSQMessage(m)
		outcome, _ := Process(ctx, msg, handler, q.retryMax)
		switch outcome {
		case Ack:
			return nil // FIN
		case Retry:
			return errRetry // REQ; nsqd bumps attempts
		case DeadLetter:
			if err := q.publishMessage(topic+".dlq", msg); err != nil {
				// Could not persist the dead letter: requeue the original.
				return errRetry
			}
			return nil // FIN the original
		}
		return nil // FIN
	}))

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
	q.producer.Stop()
	return nil
}

// Probe verifies only the NSQ producer connection to the first configured
// nsqd. It does not verify consumers, lookupd discovery, batch ack semantics or
// multi-nsqd failover; the NSQ driver is experimental and requires independent
// broker integration acceptance.
func (q *nsqQueue) Probe(ctx context.Context) error {
	if q == nil || q.producer == nil {
		return errors.New("queue: nsq producer unavailable")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return q.producer.Ping()
}
