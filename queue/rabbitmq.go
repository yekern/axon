package queue

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// rabbitMQQueue drives RabbitMQ (exchange + routing key; queue = topic).
type rabbitMQQueue struct {
	conn     *amqp.Connection
	exchange string
	retryMax int
}

func newRabbitMQ(cfg config.QueueConfig) (*rabbitMQQueue, error) {
	conn, err := amqp.Dial(cfg.RabbitMQ.URL)
	if err != nil {
		return nil, fmt.Errorf("queue: rabbitmq dial: %w", err)
	}
	return &rabbitMQQueue{
		conn:     conn,
		exchange: cfg.RabbitMQ.Exchange,
		retryMax: cfg.RetryMax,
	}, nil
}

// rabbitmqDriver registers the RabbitMQ backend; without a URL it falls back
// to the in-memory mock.
type rabbitmqDriver struct{}

func (rabbitmqDriver) Name() string { return "rabbitmq" }
func (rabbitmqDriver) Open(cfg config.QueueConfig, _ *goredis.Client) (Queue, error) {
	if cfg.RabbitMQ.URL == "" {
		return newMemoryQueue(cfg.RetryMax), nil // no instance → mock
	}
	return newRabbitMQ(cfg)
}

func (q *rabbitMQQueue) publish(ctx context.Context, ch *amqp.Channel, exchange, routingKey string, msg *Message) error {
	headers := amqp.Table{}
	for k, v := range msg.Headers {
		headers[k] = v
	}
	if msg.Attempts > 0 {
		headers["x-attempts"] = strconv.Itoa(msg.Attempts)
	}
	return ch.Publish(exchange, routingKey, false, false, amqp.Publishing{
		ContentType:  "application/octet-stream",
		Body:         msg.Body,
		Headers:      headers,
		DeliveryMode: amqp.Persistent,
		MessageId:    msg.ID,
		Timestamp:    msg.Timestamp,
	})
}

func (q *rabbitMQQueue) Publish(ctx context.Context, topic string, msg *Message, opts ...PublishOption) error {
	o := resolvePublishOptions(opts)
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}
	ch, err := q.conn.Channel()
	if err != nil {
		return fmt.Errorf("queue: rabbitmq channel: %w", err)
	}
	defer ch.Close()

	if o.Delay > 0 {
		// TTL + DLX: a per-topic delay queue dead-letters to the live queue.
		dlx := q.exchange + ".dlx"
		if err := ch.ExchangeDeclare(dlx, "direct", true, false, false, false, nil); err != nil {
			return err
		}
		delayQ := topic + ".delay"
		if _, err := ch.QueueDeclare(delayQ, true, false, false, false, amqp.Table{
			"x-message-ttl":            int64(o.Delay.Milliseconds()),
			"x-dead-letter-exchange":    dlx,
			"x-dead-letter-routing-key": topic,
		}); err != nil {
			return err
		}
		return q.publish(ctx, ch, q.exchange, delayQ, msg)
	}

	routingKey := o.RoutingKey
	if routingKey == "" {
		routingKey = topic
	}
	return q.publish(ctx, ch, q.exchange, routingKey, msg)
}

func (q *rabbitMQQueue) Consume(ctx context.Context, topic, group string, handler Handler, opts ...ConsumeOption) error {
	ch, err := q.conn.Channel()
	if err != nil {
		return fmt.Errorf("queue: rabbitmq channel: %w", err)
	}
	defer ch.Close()

	// Declare the DLX too: Publish with a delay dead-letters through it, and
	// Consume may start before the first delayed publish.
	if err := ch.ExchangeDeclare(q.exchange+".dlx", "direct", true, false, false, false, nil); err != nil {
		return err
	}
	if _, err := ch.QueueDeclare(topic, true, false, false, false, nil); err != nil {
		return err
	}
	if err := ch.QueueBind(topic, topic, q.exchange, false, nil); err != nil {
		return err
	}
	// route dead-lettered (delayed) messages into the live queue
	if err := ch.QueueBind(topic, topic, q.exchange+".dlx", false, nil); err != nil {
		return err
	}

	msgs, err := ch.Consume(topic, group, false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("queue: rabbitmq consume: %w", err)
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case d, ok := <-msgs:
			if !ok {
				return errors.New("queue: rabbitmq delivery channel closed")
			}
			msg := &Message{
				ID:        d.MessageId,
				Body:      d.Body,
				Headers:   stringTable(d.Headers),
				Timestamp: d.Timestamp,
				Attempts:  intTable(d.Headers, "x-attempts"),
			}
			outcome, _ := Process(ctx, msg, handler, q.retryMax)
			switch outcome {
			case Ack:
				_ = d.Ack(false)
			case Retry:
				msg.Attempts++
				_ = q.publish(ctx, ch, q.exchange, topic, msg)
				_ = d.Ack(false)
			case DeadLetter:
				_ = q.publish(ctx, ch, q.exchange, topic+".dlq", msg)
				_ = d.Ack(false)
			}
		}
	}
}

func (q *rabbitMQQueue) Close() error { return q.conn.Close() }

func stringTable(t amqp.Table) map[string]string {
	if len(t) == 0 {
		return nil
	}
	out := make(map[string]string, len(t))
	for k, v := range t {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

func intTable(t amqp.Table, key string) int {
	if v, ok := t[key].(string); ok {
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}
