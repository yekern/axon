package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nsqio/go-nsq"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// errRetry signals NSQ to REQ (requeue) the message; nsqd bumps its attempt
// counter, which we surface as Message.Attempts.
var errRetry = errors.New("queue: requeue")

// nsqQueue drives NSQ (topic + channel, group = channel). NSQ has no native
// delay in this client's contract, so WithDelay returns ErrUnsupported.
type nsqQueue struct {
	producer *nsq.Producer
	cfg      *nsq.Config
	nsqd     []string
	retryMax int
}

func newNSQ(cfg config.QueueConfig) (*nsqQueue, error) {
	if len(cfg.NSQ.NSQD) == 0 {
		return nil, errors.New("queue: nsq requires at least one nsqd address")
	}
	nsqCfg := nsq.NewConfig()
	nsqCfg.MaxAttempts = uint16(cfg.RetryMax)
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
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}
	return q.producer.Publish(topic, msg.Body)
}

func (q *nsqQueue) Consume(ctx context.Context, topic, group string, handler Handler, opts ...ConsumeOption) error {
	if group == "" {
		group = "default"
	}
	c, err := nsq.NewConsumer(topic, group, q.cfg)
	if err != nil {
		return fmt.Errorf("queue: nsq consumer: %w", err)
	}
	defer c.Stop()

	c.AddHandler(nsq.HandlerFunc(func(m *nsq.Message) error {
		msg := &Message{
			ID:        string(m.ID[:]),
			Body:      m.Body,
			Timestamp: time.Unix(0, m.Timestamp),
			Attempts:  int(m.Attempts),
		}
		outcome, _ := Process(ctx, msg, handler, q.retryMax)
		switch outcome {
		case Ack:
			return nil // FIN
		case Retry:
			return errRetry // REQ; nsqd bumps attempts
		case DeadLetter:
			_ = q.producer.Publish(topic+".dlq", msg.Body)
			return nil // FIN the original
		}
		return nil // FIN
	}))

	if err := c.ConnectToNSQDs(q.nsqd); err != nil {
		return fmt.Errorf("queue: nsq connect: %w", err)
	}

	<-ctx.Done()
	return ctx.Err()
}

func (q *nsqQueue) Close() error {
	q.producer.Stop()
	return nil
}
