//go:build (!axon_core && !axon_no_rabbitmq) || axon_rabbitmq

package drivers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/queue/internal/consumers"
)

const (
	rabbitConfirmTimeout = 10 * time.Second
	rabbitReconnectMin   = 100 * time.Millisecond
	rabbitReconnectMax   = 2 * time.Second
	rabbitMaxDelayMs     = int64(1<<31 - 1)
)

var (
	errRabbitDisconnected = errors.New("queue: rabbitmq delivery channel closed")
	errRabbitQueueClosed  = errors.New("queue: rabbitmq queue closed")
)

// rabbitDelayBucketsMs bounds the number of durable delay queues created per
// topic. Requested delays are rounded UP to the next bucket so delivery is
// never earlier than requested, while arbitrary millisecond values cannot
// create an unbounded number of queues.
var rabbitDelayBucketsMs = []int64{
	1, 10, 50, 100, 250, 500,
	1000, 2000, 5000, 10000, 30000,
	60000, 120000, 300000, 600000, 900000,
	1800000, 3600000, 7200000, 21600000,
	43200000, 86400000, 172800000, 345600000, 604800000,
	1209600000, 2073600000, rabbitMaxDelayMs,
}

// rabbitConn and rabbitChannel are narrow interfaces over amqp091 so tests can
// exercise reconnect, publisher confirms and topology behavior without a live
// broker. The public Queue interface is unchanged.
type rabbitConn interface {
	Channel() (rabbitChannel, error)
	Close() error
	IsClosed() bool
	NotifyClose(chan *amqp.Error) <-chan *amqp.Error
}

type rabbitChannel interface {
	ExchangeDeclare(name, kind string, durable, autoDelete, internal, noWait bool, args amqp.Table) error
	QueueDeclare(name string, durable, autoDelete, exclusive, noWait bool, args amqp.Table) (amqp.Queue, error)
	QueueBind(name, key, exchange string, noWait bool, args amqp.Table) error
	Qos(prefetchCount, prefetchSize int, global bool) error
	Consume(queue, consumer string, autoAck, exclusive, noLocal, noWait bool, args amqp.Table) (<-chan amqp.Delivery, error)
	Confirm(noWait bool) error
	PublishWithContext(ctx context.Context, exchange, key string, mandatory, immediate bool, msg amqp.Publishing) error
	NotifyPublish(confirm chan amqp.Confirmation) chan amqp.Confirmation
	NotifyReturn(c chan amqp.Return) chan amqp.Return
	Close() error
}

// realRabbitConn / realRabbitChannel adapt amqp091 types to the narrow
// interfaces above.
type realRabbitConn struct{ c *amqp.Connection }

func (r realRabbitConn) Channel() (rabbitChannel, error) {
	ch, err := r.c.Channel()
	if err != nil {
		return nil, err
	}
	return realRabbitChannel{c: ch}, nil
}
func (r realRabbitConn) Close() error   { return r.c.Close() }
func (r realRabbitConn) IsClosed() bool { return r.c.IsClosed() }
func (r realRabbitConn) NotifyClose(c chan *amqp.Error) <-chan *amqp.Error {
	return r.c.NotifyClose(c)
}

type realRabbitChannel struct{ c *amqp.Channel }

func (r realRabbitChannel) ExchangeDeclare(name, kind string, durable, autoDelete, internal, noWait bool, args amqp.Table) error {
	return r.c.ExchangeDeclare(name, kind, durable, autoDelete, internal, noWait, args)
}
func (r realRabbitChannel) QueueDeclare(name string, durable, autoDelete, exclusive, noWait bool, args amqp.Table) (amqp.Queue, error) {
	return r.c.QueueDeclare(name, durable, autoDelete, exclusive, noWait, args)
}
func (r realRabbitChannel) QueueBind(name, key, exchange string, noWait bool, args amqp.Table) error {
	return r.c.QueueBind(name, key, exchange, noWait, args)
}
func (r realRabbitChannel) Qos(prefetchCount, prefetchSize int, global bool) error {
	return r.c.Qos(prefetchCount, prefetchSize, global)
}
func (r realRabbitChannel) Consume(queue, consumer string, autoAck, exclusive, noLocal, noWait bool, args amqp.Table) (<-chan amqp.Delivery, error) {
	return r.c.Consume(queue, consumer, autoAck, exclusive, noLocal, noWait, args)
}
func (r realRabbitChannel) Confirm(noWait bool) error { return r.c.Confirm(noWait) }
func (r realRabbitChannel) PublishWithContext(ctx context.Context, exchange, key string, mandatory, immediate bool, msg amqp.Publishing) error {
	return r.c.PublishWithContext(ctx, exchange, key, mandatory, immediate, msg)
}
func (r realRabbitChannel) NotifyPublish(confirm chan amqp.Confirmation) chan amqp.Confirmation {
	return r.c.NotifyPublish(confirm)
}
func (r realRabbitChannel) NotifyReturn(c chan amqp.Return) chan amqp.Return {
	return r.c.NotifyReturn(c)
}
func (r realRabbitChannel) Close() error { return r.c.Close() }

func dialRabbitConn(url string) (rabbitConn, error) {
	conn, err := amqp.Dial(url)
	if err != nil {
		return nil, err
	}
	return realRabbitConn{c: conn}, nil
}

// rabbitMQQueue drives RabbitMQ (exchange + routing key; queue = topic).
type rabbitMQQueue struct {
	url            string
	exchange       string
	retryMax       int
	dial           func(string) (rabbitConn, error)
	reconnectDelay time.Duration

	mu        sync.Mutex
	conn      rabbitConn
	closed    bool
	closedCh  chan struct{}
	dialing   *rabbitDial
	consumers *consumers.Registry
}

type rabbitDial struct {
	done chan struct{}
	err  error
}

func newRabbitMQ(cfg config.QueueConfig) (*rabbitMQQueue, error) {
	return newRabbitMQWithDial(cfg, dialRabbitConn)
}

func newRabbitMQWithDial(cfg config.QueueConfig, dial func(string) (rabbitConn, error)) (*rabbitMQQueue, error) {
	q := &rabbitMQQueue{
		url:            cfg.RabbitMQ.URL,
		exchange:       cfg.RabbitMQ.Exchange,
		retryMax:       cfg.RetryMax,
		dial:           dial,
		reconnectDelay: rabbitReconnectMin,
		closedCh:       make(chan struct{}),
		consumers:      consumers.New(),
	}
	if _, err := q.getConn(context.Background()); err != nil {
		return nil, fmt.Errorf("queue: rabbitmq dial: %w", err)
	}
	return q, nil
}

// rabbitmqDriver registers the RabbitMQ backend; without a URL it falls back
// to the in-memory mock.
type rabbitmqDriver struct{}

func (rabbitmqDriver) Name() string { return "rabbitmq" }
func (rabbitmqDriver) Open(cfg config.QueueConfig, _ *goredis.Client) (Queue, error) {
	if cfg.RabbitMQ.URL == "" {
		return nil, ErrNoInstance // no instance → caller maps to memory mock
	}
	return newRabbitMQ(cfg)
}

func (q *rabbitMQQueue) watchConn(conn rabbitConn) {
	if conn == nil {
		return
	}
	closeCh := conn.NotifyClose(make(chan *amqp.Error, 1))
	if closeCh == nil {
		return
	}
	<-closeCh
	q.mu.Lock()
	if q.conn == conn {
		q.conn = nil
	}
	q.mu.Unlock()
}

func (q *rabbitMQQueue) getConn(ctx context.Context) (rabbitConn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return nil, errRabbitQueueClosed
		}
		if q.conn != nil && !q.conn.IsClosed() {
			conn := q.conn
			q.mu.Unlock()
			return conn, nil
		}
		if d := q.dialing; d != nil {
			q.mu.Unlock()
			select {
			case <-d.done:
				if d.err != nil {
					return nil, d.err
				}
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-q.closedCh:
				return nil, errRabbitQueueClosed
			}
		}
		d := &rabbitDial{done: make(chan struct{})}
		q.dialing = d
		dial := q.dial
		if dial == nil {
			dial = dialRabbitConn
		}
		url := q.url
		q.mu.Unlock()

		go func() {
			conn, err := dial(url)
			q.mu.Lock()
			if q.dialing == d {
				q.dialing = nil
			}
			switch {
			case err != nil:
				d.err = err
				q.mu.Unlock()
			case q.closed:
				d.err = errRabbitQueueClosed
				q.mu.Unlock()
				_ = conn.Close()
			default:
				q.conn = conn
				go q.watchConn(conn)
				q.mu.Unlock()
			}
			close(d.done)
		}()
		select {
		case <-d.done:
			if d.err != nil {
				return nil, d.err
			}
			continue
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-q.closedCh:
			return nil, errRabbitQueueClosed
		}
	}
}

func (q *rabbitMQQueue) invalidateConn(conn rabbitConn) {
	q.mu.Lock()
	if q.conn == conn {
		q.conn = nil
	}
	q.mu.Unlock()
	if conn != nil && !conn.IsClosed() {
		_ = conn.Close()
	}
}

func (q *rabbitMQQueue) openChannel(ctx context.Context, confirm bool) (rabbitChannel, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		conn, err := q.getConn(ctx)
		if err != nil {
			return nil, err
		}
		ch, err := conn.Channel()
		if err != nil {
			lastErr = err
			q.invalidateConn(conn)
			continue
		}
		if confirm {
			if err := ch.Confirm(false); err != nil {
				_ = ch.Close()
				lastErr = err
				q.invalidateConn(conn)
				continue
			}
		}
		return ch, nil
	}
	if lastErr == nil {
		lastErr = errors.New("channel unavailable")
	}
	return nil, fmt.Errorf("queue: rabbitmq channel: %w", lastErr)
}

func (q *rabbitMQQueue) Publish(ctx context.Context, topic string, msg *Message, opts ...PublishOption) error {
	if msg == nil {
		return errors.New("queue: rabbitmq publish with nil message")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	o := resolvePublishOptions(opts)
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}
	ch, err := q.openChannel(ctx, true)
	if err != nil {
		return err
	}
	defer ch.Close()
	if err := q.declareTopology(ch, topic); err != nil {
		return fmt.Errorf("queue: rabbitmq topology: %w", err)
	}

	if o.Delay > 0 {
		// Queue-level TTL per bounded bucket avoids RabbitMQ head-of-line
		// blocking while keeping the number of durable delay queues per topic
		// finite. Delays round up so delivery is never earlier than requested.
		ttlMs, err := rabbitDelayTTL(o.Delay)
		if err != nil {
			return err
		}
		dlx := q.dlxName(topic)
		delayQ := fmt.Sprintf("%s.delay.%d", topic, ttlMs)
		if _, err := ch.QueueDeclare(delayQ, true, false, false, false, amqp.Table{
			"x-message-ttl":             int32(ttlMs),
			"x-dead-letter-exchange":    dlx,
			"x-dead-letter-routing-key": topic,
		}); err != nil {
			return fmt.Errorf("queue: rabbitmq declare delay queue %s: %w", delayQ, err)
		}
		if q.exchange != "" {
			// Route the delay queue through the named exchange.
			if err := ch.QueueBind(delayQ, delayQ, q.exchange, false, nil); err != nil {
				return fmt.Errorf("queue: rabbitmq bind delay queue %s: %w", delayQ, err)
			}
		}
		return q.publishConfirmed(ctx, ch, q.exchange, delayQ, msg)
	}

	routingKey := o.RoutingKey
	if routingKey == "" {
		routingKey = topic
	}
	return q.publishConfirmed(ctx, ch, q.exchange, routingKey, msg)
}

func rabbitDelayTTL(delay time.Duration) (int64, error) {
	if delay <= 0 {
		return 0, nil
	}
	if delay > time.Duration(rabbitMaxDelayMs)*time.Millisecond {
		return 0, fmt.Errorf("queue: rabbitmq delay %s exceeds max supported %dms", delay, rabbitMaxDelayMs)
	}
	ms := int64((delay + time.Millisecond - 1) / time.Millisecond)
	if ms < 1 {
		ms = 1
	}
	for _, bucket := range rabbitDelayBucketsMs {
		if bucket >= ms {
			return bucket, nil
		}
	}
	return rabbitMaxDelayMs, nil
}

// publishConfirmed publishes with mandatory=true and waits for a broker
// publisher confirm, failing on nack, unroutable mandatory return, timeout or
// connection loss. Callers pass a channel already in confirm mode.
func (q *rabbitMQQueue) publishConfirmed(ctx context.Context, ch rabbitChannel, exchange, routingKey string, msg *Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	headers := amqp.Table{}
	for k, v := range msg.Headers {
		headers[k] = v
	}
	if msg.Attempts > 0 {
		headers["x-attempts"] = strconv.Itoa(msg.Attempts)
	}
	confirms := ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	returns := ch.NotifyReturn(make(chan amqp.Return, 1))
	if err := ch.PublishWithContext(ctx, exchange, routingKey, true, false, amqp.Publishing{
		ContentType:  "application/octet-stream",
		Body:         msg.Body,
		Headers:      headers,
		DeliveryMode: amqp.Persistent,
		MessageId:    msg.ID,
		Timestamp:    msg.Timestamp,
	}); err != nil {
		return fmt.Errorf("queue: rabbitmq publish: %w", err)
	}
	timer := time.NewTimer(rabbitConfirmTimeout)
	defer timer.Stop()
	var returned *amqp.Return
	for {
		select {
		case ret, ok := <-returns:
			if !ok {
				returns = nil
				continue
			}
			r := ret
			returned = &r
		case conf, ok := <-confirms:
			if !ok {
				return errors.New("queue: rabbitmq publish confirm channel closed")
			}
			if returned != nil {
				return fmt.Errorf("queue: rabbitmq publish returned: %s", returned.ReplyText)
			}
			if !conf.Ack {
				return errors.New("queue: rabbitmq publish nacked")
			}
			// Return and confirm listeners are separate channels; check for a
			// mandatory return delivered together with the ack.
			select {
			case ret, ok := <-returns:
				if ok {
					return fmt.Errorf("queue: rabbitmq publish returned: %s", ret.ReplyText)
				}
			default:
			}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errors.New("queue: rabbitmq publish confirm timeout")
		}
	}
}

func (q *rabbitMQQueue) publishRouting(ctx context.Context, routingKey string, msg *Message) error {
	ch, err := q.openChannel(ctx, true)
	if err != nil {
		return err
	}
	defer ch.Close()
	if err := q.ensureExchange(ch); err != nil {
		return fmt.Errorf("queue: rabbitmq exchange: %w", err)
	}
	return q.publishConfirmed(ctx, ch, q.exchange, routingKey, msg)
}

// dlxName returns the dead-letter exchange name for a topic; with the default
// exchange (""), each topic owns its own DLX so delayed messages still route.
func (q *rabbitMQQueue) dlxName(topic string) string {
	if q.exchange != "" {
		return q.exchange + ".dlx"
	}
	return topic + ".dlx"
}

// ensureExchange declares the configured named exchange (topic). The default
// exchange ("" → direct routing by queue name) needs no declaration/binding.
func (q *rabbitMQQueue) ensureExchange(ch rabbitChannel) error {
	if q.exchange == "" {
		return nil
	}
	return ch.ExchangeDeclare(q.exchange, "topic", true, false, false, false, nil)
}

// declareTopology ensures the exchange, live queue, DLX, dead-letter queue and
// bindings exist. Called by both Publish and Consume so messages published
// before the first consumer are not silently unroutable/dropped.
func (q *rabbitMQQueue) declareTopology(ch rabbitChannel, topic string) error {
	if err := q.ensureExchange(ch); err != nil {
		return err
	}
	dlx := q.dlxName(topic)
	if err := ch.ExchangeDeclare(dlx, "direct", true, false, false, false, nil); err != nil {
		return err
	}
	if _, err := ch.QueueDeclare(topic, true, false, false, false, nil); err != nil {
		return err
	}
	if q.exchange != "" {
		if err := ch.QueueBind(topic, topic, q.exchange, false, nil); err != nil {
			return err
		}
	}
	// route dead-lettered (delayed) messages into the live queue
	if err := ch.QueueBind(topic, topic, dlx, false, nil); err != nil {
		return err
	}
	if _, err := ch.QueueDeclare(topic+".dlq", true, false, false, false, nil); err != nil {
		return err
	}
	if q.exchange != "" {
		if err := ch.QueueBind(topic+".dlq", topic+".dlq", q.exchange, false, nil); err != nil {
			return err
		}
	}
	return nil
}

func (q *rabbitMQQueue) Consume(ctx context.Context, topic, group string, handler Handler, opts ...ConsumeOption) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, finish, err := q.consumers.Start(ctx)
	if err != nil {
		return err
	}
	defer finish()
	ctx = runCtx
	o := resolveConsumeOptions(opts)
	conc := o.Concurrency
	if conc < 1 {
		conc = 1
	}
	delay := q.reconnectDelay
	if delay <= 0 {
		delay = rabbitReconnectMin
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := q.consumeOnce(ctx, topic, group, handler, conc)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		delay *= 2
		if delay > rabbitReconnectMax {
			delay = rabbitReconnectMax
		}
	}
}

func (q *rabbitMQQueue) consumeOnce(ctx context.Context, topic, group string, handler Handler, conc int) error {
	conn, err := q.getConn(ctx)
	if err != nil {
		return err
	}
	ch, err := conn.Channel()
	if err != nil {
		q.invalidateConn(conn)
		return fmt.Errorf("queue: rabbitmq channel: %w", err)
	}
	defer ch.Close()

	if err := q.declareTopology(ch, topic); err != nil {
		return fmt.Errorf("queue: rabbitmq topology: %w", err)
	}
	if err := ch.Qos(conc, 0, false); err != nil {
		return fmt.Errorf("queue: rabbitmq qos: %w", err)
	}
	msgs, err := ch.Consume(topic, group, false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("queue: rabbitmq consume: %w", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var errOnce sync.Once
	var workerErr error
	fail := func(err error) {
		errOnce.Do(func() { workerErr = err })
		cancel()
	}
	for range conc {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-runCtx.Done():
					return
				case d, ok := <-msgs:
					if !ok {
						fail(errRabbitDisconnected)
						return
					}
					msg := &Message{
						ID:        d.MessageId,
						Body:      d.Body,
						Headers:   stringTable(d.Headers),
						Timestamp: d.Timestamp,
						Attempts:  intTable(d.Headers, "x-attempts"),
					}
					outcome, _ := Process(runCtx, msg, handler, q.retryMax)
					switch outcome {
					case Ack:
						_ = d.Ack(false)
					case Retry:
						msg.Attempts++
						if err := q.publishRouting(runCtx, topic, msg); err != nil {
							// Requeue the original when the retry copy cannot be written.
							_ = d.Nack(false, true)
							continue
						}
						_ = d.Ack(false)
					case DeadLetter:
						if err := q.publishRouting(runCtx, topic+".dlq", msg); err != nil {
							_ = d.Nack(false, true)
							continue
						}
						_ = d.Ack(false)
					}
				}
			}
		}()
	}
	wg.Wait()
	if workerErr != nil {
		return workerErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errRabbitDisconnected
}

func (q *rabbitMQQueue) Close() error {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		if q.closedCh != nil {
			close(q.closedCh)
		}
	}
	conn := q.conn
	q.conn = nil
	q.mu.Unlock()
	var errs []error
	if q.consumers != nil {
		if err := q.consumers.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if conn != nil {
		if err := conn.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Probe reports whether the RabbitMQ connection is still open.
func (q *rabbitMQQueue) Probe(context.Context) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.conn == nil || q.conn.IsClosed() {
		return errors.New("queue: rabbitmq connection closed")
	}
	return nil
}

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
