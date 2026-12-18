//go:build !axon_core && !axon_no_rocketmq && !axon_no_rabbitmq && !axon_no_nsq

package drivers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/yekern/axon/config"
)

type fakeRabbitPublish struct {
	exchange  string
	key       string
	mandatory bool
	immediate bool
	msg       amqp.Publishing
}

type fakeRabbitNetwork struct {
	mu           sync.Mutex
	ack          bool
	noConfirm    bool
	returnMsg    *amqp.Return
	closeConfirm bool
	dialErr      error
	dialCount    int
	conns        []*fakeRabbitConn
	publishes    []fakeRabbitPublish
}

func newFakeRabbitNetwork() *fakeRabbitNetwork {
	return &fakeRabbitNetwork{ack: true}
}

func (n *fakeRabbitNetwork) dial(string) (rabbitConn, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.dialErr != nil {
		return nil, n.dialErr
	}
	n.dialCount++
	conn := &fakeRabbitConn{
		network:   n,
		queues:    make(map[string]amqp.Table),
		exchanges: make(map[string]string),
	}
	n.conns = append(n.conns, conn)
	return conn, nil
}

func (n *fakeRabbitNetwork) dials() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dialCount
}

func (n *fakeRabbitNetwork) conn(i int) *fakeRabbitConn {
	n.mu.Lock()
	defer n.mu.Unlock()
	if i < 0 || i >= len(n.conns) {
		return nil
	}
	return n.conns[i]
}

func (n *fakeRabbitNetwork) published() []fakeRabbitPublish {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]fakeRabbitPublish(nil), n.publishes...)
}

func (n *fakeRabbitNetwork) consumeChannels() []*fakeRabbitChannel {
	n.mu.Lock()
	conns := append([]*fakeRabbitConn(nil), n.conns...)
	n.mu.Unlock()
	var out []*fakeRabbitChannel
	for _, conn := range conns {
		conn.mu.Lock()
		for _, ch := range conn.channels {
			ch.mu.Lock()
			called := ch.consumeCalled
			ch.mu.Unlock()
			if called {
				out = append(out, ch)
			}
		}
		conn.mu.Unlock()
	}
	return out
}

func (n *fakeRabbitNetwork) queueTables() map[string]amqp.Table {
	n.mu.Lock()
	conns := append([]*fakeRabbitConn(nil), n.conns...)
	n.mu.Unlock()
	out := make(map[string]amqp.Table)
	for _, conn := range conns {
		conn.mu.Lock()
		for name, args := range conn.queues {
			out[name] = args
		}
		conn.mu.Unlock()
	}
	return out
}

type fakeRabbitConn struct {
	network *fakeRabbitNetwork

	mu          sync.Mutex
	closed      bool
	notifyClose chan *amqp.Error
	channels    []*fakeRabbitChannel
	queues      map[string]amqp.Table
	exchanges   map[string]string
}

func (c *fakeRabbitConn) Channel() (rabbitChannel, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errors.New("fake rabbit connection closed")
	}
	ch := &fakeRabbitChannel{
		conn:       c,
		deliveries: make(chan amqp.Delivery, 16),
	}
	c.channels = append(c.channels, ch)
	return ch, nil
}

func (c *fakeRabbitConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	closeCh := c.notifyClose
	channels := append([]*fakeRabbitChannel(nil), c.channels...)
	c.mu.Unlock()
	if closeCh != nil {
		close(closeCh)
	}
	for _, ch := range channels {
		ch.closeDeliveries()
	}
	return nil
}

func (c *fakeRabbitConn) IsClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *fakeRabbitConn) NotifyClose(ch chan *amqp.Error) <-chan *amqp.Error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.notifyClose = ch
	if c.closed {
		close(ch)
	}
	return ch
}

type fakeRabbitChannel struct {
	conn *fakeRabbitConn

	mu               sync.Mutex
	closed           bool
	confirm          bool
	confirmCh        chan amqp.Confirmation
	returnCh         chan amqp.Return
	deliveries       chan amqp.Delivery
	deliveriesClosed bool
	consumeCalled    bool
	publishes        []fakeRabbitPublish
}

func (ch *fakeRabbitChannel) ExchangeDeclare(name, kind string, durable, autoDelete, internal, noWait bool, args amqp.Table) error {
	ch.conn.mu.Lock()
	ch.conn.exchanges[name] = kind
	ch.conn.mu.Unlock()
	return nil
}

func (ch *fakeRabbitChannel) QueueDeclare(name string, durable, autoDelete, exclusive, noWait bool, args amqp.Table) (amqp.Queue, error) {
	ch.conn.mu.Lock()
	copied := amqp.Table{}
	for k, v := range args {
		copied[k] = v
	}
	ch.conn.queues[name] = copied
	ch.conn.mu.Unlock()
	return amqp.Queue{Name: name}, nil
}

func (ch *fakeRabbitChannel) QueueBind(name, key, exchange string, noWait bool, args amqp.Table) error {
	return nil
}

func (ch *fakeRabbitChannel) Qos(prefetchCount, prefetchSize int, global bool) error {
	return nil
}

func (ch *fakeRabbitChannel) Consume(queue, consumer string, autoAck, exclusive, noLocal, noWait bool, args amqp.Table) (<-chan amqp.Delivery, error) {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	ch.consumeCalled = true
	return ch.deliveries, nil
}

func (ch *fakeRabbitChannel) Confirm(noWait bool) error {
	ch.mu.Lock()
	ch.confirm = true
	ch.mu.Unlock()
	return nil
}

func (ch *fakeRabbitChannel) NotifyPublish(confirm chan amqp.Confirmation) chan amqp.Confirmation {
	ch.mu.Lock()
	ch.confirmCh = confirm
	ch.mu.Unlock()
	return confirm
}

func (ch *fakeRabbitChannel) NotifyReturn(c chan amqp.Return) chan amqp.Return {
	ch.mu.Lock()
	ch.returnCh = c
	ch.mu.Unlock()
	return c
}

func (ch *fakeRabbitChannel) PublishWithContext(ctx context.Context, exchange, key string, mandatory, immediate bool, msg amqp.Publishing) error {
	ch.mu.Lock()
	rec := fakeRabbitPublish{exchange: exchange, key: key, mandatory: mandatory, immediate: immediate, msg: msg}
	ch.publishes = append(ch.publishes, rec)
	confirmCh := ch.confirmCh
	returnCh := ch.returnCh
	ch.mu.Unlock()
	ch.conn.network.mu.Lock()
	ch.conn.network.publishes = append(ch.conn.network.publishes, rec)
	ch.conn.network.mu.Unlock()

	ch.conn.network.mu.Lock()
	ack := ch.conn.network.ack
	noConfirm := ch.conn.network.noConfirm
	returnMsg := ch.conn.network.returnMsg
	closeConfirm := ch.conn.network.closeConfirm
	ch.conn.network.mu.Unlock()

	if returnMsg != nil && returnCh != nil {
		select {
		case returnCh <- *returnMsg:
		default:
		}
	}
	if closeConfirm {
		if confirmCh != nil {
			close(confirmCh)
		}
		return nil
	}
	if noConfirm {
		return nil
	}
	if confirmCh != nil {
		confirmCh <- amqp.Confirmation{Ack: ack, DeliveryTag: 1}
	}
	return nil
}

func (ch *fakeRabbitChannel) Close() error {
	ch.mu.Lock()
	ch.closed = true
	ch.mu.Unlock()
	ch.closeDeliveries()
	return nil
}

func (ch *fakeRabbitChannel) closeDeliveries() {
	ch.mu.Lock()
	if !ch.deliveriesClosed {
		ch.deliveriesClosed = true
		close(ch.deliveries)
	}
	ch.mu.Unlock()
}

func (ch *fakeRabbitChannel) sendDelivery(id string) {
	ch.mu.Lock()
	closed := ch.deliveriesClosed
	ch.mu.Unlock()
	if closed {
		return
	}
	ch.deliveries <- amqp.Delivery{
		MessageId:    id,
		Body:         []byte("body"),
		DeliveryTag:  1,
		Acknowledger: fakeAcknowledger{},
		Headers:      amqp.Table{},
	}
}

type fakeAcknowledger struct{}

func (fakeAcknowledger) Ack(uint64, bool) error        { return nil }
func (fakeAcknowledger) Nack(uint64, bool, bool) error { return nil }
func (fakeAcknowledger) Reject(uint64, bool) error     { return nil }

func fakeRabbitConfig() config.QueueConfig {
	return config.QueueConfig{
		RabbitMQ: config.RabbitMQConfig{URL: "amqp://test", Exchange: "axon.exchange"},
		RetryMax: 2,
	}
}

func waitForRabbit(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestRabbitMQPublishConfirmsAndMandatoryReturn(t *testing.T) {
	ctx := context.Background()
	n := newFakeRabbitNetwork()
	q, err := newRabbitMQWithDial(fakeRabbitConfig(), n.dial)
	if err != nil {
		t.Fatalf("newRabbitMQWithDial: %v", err)
	}
	defer q.Close()
	if err := q.Publish(ctx, "orders", &Message{ID: "ok", Body: []byte("payload")}); err != nil {
		t.Fatalf("Publish ack: %v", err)
	}
	pubs := n.published()
	if len(pubs) != 1 {
		t.Fatalf("published = %d, want 1", len(pubs))
	}
	if !pubs[0].mandatory {
		t.Fatal("Publish must set mandatory=true for unroutable detection")
	}
	if pubs[0].key != "orders" {
		t.Fatalf("routing key = %q, want orders", pubs[0].key)
	}

	n.ack = false
	if err := q.Publish(ctx, "orders", &Message{ID: "nack", Body: []byte("x")}); err == nil || !strings.Contains(err.Error(), "nacked") {
		t.Fatalf("nacked publish error = %v, want nack error", err)
	}

	n.ack = true
	n.returnMsg = &amqp.Return{ReplyCode: 312, ReplyText: "NO_ROUTE"}
	if err := q.Publish(ctx, "orders", &Message{ID: "return", Body: []byte("x")}); err == nil || !strings.Contains(err.Error(), "returned") {
		t.Fatalf("returned publish error = %v, want mandatory return error", err)
	}
	n.returnMsg = nil

	n.closeConfirm = true
	if err := q.Publish(ctx, "orders", &Message{ID: "closed", Body: []byte("x")}); err == nil || !strings.Contains(err.Error(), "confirm channel closed") {
		t.Fatalf("closed confirm error = %v, want confirm channel error", err)
	}
	n.closeConfirm = false

	n.noConfirm = true
	timeoutCtx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if err := q.Publish(timeoutCtx, "orders", &Message{ID: "timeout", Body: []byte("x")}); err == nil {
		t.Fatal("publish without broker confirm should timeout")
	}
}

func TestRabbitMQReconnectPublishAfterConnectionClose(t *testing.T) {
	ctx := context.Background()
	n := newFakeRabbitNetwork()
	q, err := newRabbitMQWithDial(fakeRabbitConfig(), n.dial)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if n.dials() != 1 {
		t.Fatalf("initial dials = %d, want 1", n.dials())
	}
	if err := n.conn(0).Close(); err != nil {
		t.Fatal(err)
	}
	if err := q.Publish(ctx, "orders", &Message{ID: "after-close", Body: []byte("x")}); err != nil {
		t.Fatalf("Publish after close: %v", err)
	}
	if n.dials() < 2 {
		t.Fatalf("dial count = %d, want reconnect dial", n.dials())
	}
	if err := q.Probe(ctx); err != nil {
		t.Fatalf("Probe after reconnect: %v", err)
	}
}

func TestRabbitMQConsumeReconnectsAfterConnectionClose(t *testing.T) {
	n := newFakeRabbitNetwork()
	q, err := newRabbitMQWithDial(fakeRabbitConfig(), n.dial)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	q.reconnectDelay = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- q.Consume(ctx, "orders", "workers", func(_ context.Context, m *Message) error {
			got <- m.ID
			return nil
		}, WithConcurrency(1))
	}()

	waitForRabbit(t, "first consumer channel", func() bool { return len(n.consumeChannels()) == 1 })
	if err := n.conn(0).Close(); err != nil {
		t.Fatal(err)
	}
	waitForRabbit(t, "reconnected consumer channel", func() bool { return len(n.consumeChannels()) >= 2 })
	channels := n.consumeChannels()
	channels[len(channels)-1].sendDelivery("after-reconnect")
	select {
	case id := <-got:
		if id != "after-reconnect" {
			t.Fatalf("consumed id = %q", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("consumer did not receive message after reconnect")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume error = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Consume did not stop after cancellation")
	}
}

func TestRabbitMQCloseCancelsConsumer(t *testing.T) {
	n := newFakeRabbitNetwork()
	q, err := newRabbitMQWithDial(fakeRabbitConfig(), n.dial)
	if err != nil {
		t.Fatalf("newRabbitMQWithDial: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- q.Consume(context.Background(), "orders", "workers", func(context.Context, *Message) error {
			return nil
		}, WithConcurrency(1))
	}()
	waitForRabbit(t, "consumer channel", func() bool { return len(n.consumeChannels()) == 1 })
	if err := q.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RabbitMQ Consume did not exit after Close")
	}
	if err := q.Consume(context.Background(), "orders", "workers", func(context.Context, *Message) error {
		return nil
	}); err == nil {
		t.Fatal("Consume after Close succeeded, want error")
	}
}

func TestRabbitMQCloseDoesNotBlockOnBlockedDial(t *testing.T) {
	n := newFakeRabbitNetwork()
	var calls atomic.Int32
	dialStarted := make(chan struct{})
	releaseDial := make(chan struct{})
	var startOnce sync.Once
	dial := func(url string) (rabbitConn, error) {
		if calls.Add(1) == 1 {
			return n.dial(url)
		}
		startOnce.Do(func() { close(dialStarted) })
		<-releaseDial
		return n.dial(url)
	}
	q, err := newRabbitMQWithDial(fakeRabbitConfig(), dial)
	if err != nil {
		t.Fatalf("newRabbitMQWithDial: %v", err)
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseDial) }) }
	defer release()

	if err := n.conn(0).Close(); err != nil {
		t.Fatal(err)
	}
	pubDone := make(chan error, 1)
	go func() {
		pubDone <- q.Publish(context.Background(), "orders", &Message{ID: "blocked", Body: []byte("x")})
	}()
	select {
	case <-dialStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("reconnect dial did not start")
	}

	start := time.Now()
	closeErr := q.Close()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Close blocked for %v while dial was in flight, want bounded", elapsed)
	}
	if closeErr != nil {
		t.Fatalf("Close = %v, want nil with no active consumers", closeErr)
	}

	release()
	select {
	case err := <-pubDone:
		if err == nil {
			t.Fatal("Publish succeeded after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Publish did not exit after delayed dial completed")
	}
	waitForRabbit(t, "delayed dial connection closed", func() bool {
		c := n.conn(1)
		return c != nil && c.IsClosed()
	})
	if err := q.Probe(context.Background()); err == nil {
		t.Fatal("Probe succeeded on closed queue")
	}
}

func TestRabbitMQCloseCancelsConsumerWaitingOnDial(t *testing.T) {
	n := newFakeRabbitNetwork()
	var calls atomic.Int32
	dialStarted := make(chan struct{})
	releaseDial := make(chan struct{})
	var startOnce sync.Once
	dial := func(url string) (rabbitConn, error) {
		if calls.Add(1) == 1 {
			return n.dial(url)
		}
		startOnce.Do(func() { close(dialStarted) })
		<-releaseDial
		return n.dial(url)
	}
	q, err := newRabbitMQWithDial(fakeRabbitConfig(), dial)
	if err != nil {
		t.Fatalf("newRabbitMQWithDial: %v", err)
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseDial) }) }
	defer release()
	q.reconnectDelay = 10 * time.Millisecond

	done := make(chan error, 1)
	go func() {
		done <- q.Consume(context.Background(), "orders", "workers", func(context.Context, *Message) error {
			return nil
		}, WithConcurrency(1))
	}()
	waitForRabbit(t, "initial consumer channel", func() bool { return len(n.consumeChannels()) == 1 })
	if err := n.conn(0).Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-dialStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("consumer reconnect dial did not start")
	}

	start := time.Now()
	closeErr := q.Close()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Close blocked for %v while consumer waited on dial, want bounded", elapsed)
	}
	if closeErr != nil {
		t.Fatalf("Close = %v, want nil after consumer cancellation", closeErr)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Consume did not exit after Close")
	}

	release()
	waitForRabbit(t, "delayed dial connection closed", func() bool {
		c := n.conn(1)
		return c != nil && c.IsClosed()
	})
}

func TestRabbitMQConcurrentPublishReusesSingleReconnectDial(t *testing.T) {
	n := newFakeRabbitNetwork()
	var calls atomic.Int32
	dialStarted := make(chan struct{})
	releaseDial := make(chan struct{})
	var startOnce sync.Once
	dial := func(url string) (rabbitConn, error) {
		if calls.Add(1) == 1 {
			return n.dial(url)
		}
		startOnce.Do(func() { close(dialStarted) })
		<-releaseDial
		return n.dial(url)
	}
	q, err := newRabbitMQWithDial(fakeRabbitConfig(), dial)
	if err != nil {
		t.Fatalf("newRabbitMQWithDial: %v", err)
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseDial) }) }
	defer release()
	defer q.Close()

	if err := n.conn(0).Close(); err != nil {
		t.Fatal(err)
	}
	const publishers = 5
	errs := make(chan error, publishers)
	for i := range publishers {
		go func(i int) {
			errs <- q.Publish(context.Background(), "orders", &Message{
				ID:   fmt.Sprintf("publish-%d", i),
				Body: []byte("x"),
			})
		}(i)
	}
	select {
	case <-dialStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("single reconnect dial did not start")
	}
	release()
	for range publishers {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent Publish: %v", err)
		}
	}
	if got := n.dials(); got != 2 {
		t.Fatalf("dials = %d, want 2 (initial + one reconnect)", got)
	}
}

func TestRabbitMQDelayBucketsBounded(t *testing.T) {
	ctx := context.Background()
	n := newFakeRabbitNetwork()
	q, err := newRabbitMQWithDial(fakeRabbitConfig(), n.dial)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()

	delays := []time.Duration{
		time.Millisecond, 7 * time.Millisecond, 60 * time.Millisecond,
		300 * time.Millisecond, 1500 * time.Millisecond, 42 * time.Second,
		7 * time.Minute, 3 * time.Hour, 30 * time.Hour,
	}
	for i := 0; i < 30; i++ {
		delays = append(delays, time.Duration(i*i*137+1)*time.Millisecond)
	}
	for i, d := range delays {
		if err := q.Publish(ctx, "orders", &Message{ID: fmt.Sprintf("d%d", i), Body: []byte("x")}, WithDelay(d)); err != nil {
			t.Fatalf("Publish delay %s: %v", d, err)
		}
	}
	queues := n.queueTables()
	delayCount := 0
	for name, args := range queues {
		if !strings.Contains(name, ".delay.") {
			continue
		}
		delayCount++
		ttl, ok := args["x-message-ttl"].(int32)
		if !ok || ttl <= 0 {
			t.Fatalf("delay queue %s TTL = %v, want positive int32", name, args["x-message-ttl"])
		}
	}
	if delayCount == 0 || delayCount > len(rabbitDelayBucketsMs) {
		t.Fatalf("delay queue count = %d, want 1..%d", delayCount, len(rabbitDelayBucketsMs))
	}
	if got := len(n.published()); got != len(delays) {
		t.Fatalf("published = %d, want %d", got, len(delays))
	}
	if err := q.Publish(ctx, "orders", &Message{ID: "too-long", Body: []byte("x")},
		WithDelay(time.Duration(rabbitMaxDelayMs+1)*time.Millisecond)); err == nil || !strings.Contains(err.Error(), "exceeds max") {
		t.Fatalf("oversized delay error = %v, want exceeds max", err)
	}
}
