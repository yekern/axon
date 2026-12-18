package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
)

const (
	defaultRedisBusChannel   = "axon:ws:bus"
	defaultBusCloseTimeout   = 2 * time.Second
	defaultBusConnectTimeout = 2 * time.Second
	defaultBusReconnectMin   = 50 * time.Millisecond
	defaultBusReconnectMax   = 2 * time.Second
)

// DefaultBusChannel derives a per-application Redis pub/sub channel so two
// applications sharing a Redis server do not receive each other's broadcasts.
func DefaultBusChannel(appName, env string) string {
	name := strings.TrimSpace(appName)
	if name == "" {
		name = "axon"
	}
	env = strings.TrimSpace(env)
	if env == "" {
		env = "local"
	}
	return defaultRedisBusChannel + ":" + name + ":" + env
}

// Message is a cross-instance targeted payload. A non-empty User targets
// connections authenticated as that user; a non-empty Room targets connections
// joined to that room; both empty broadcasts to every connection.
type Message struct {
	Origin string `json:"origin,omitempty"` // publishing instance id (self-echo skip)
	User   string `json:"user,omitempty"`
	Room   string `json:"room,omitempty"`
	Data   []byte `json:"data"`
}

// Bus carries cross-instance broadcasts over redis pub/sub. A nil Bus means
// single-instance mode (local delivery only, no pub/sub).
type Bus interface {
	Publish(ctx context.Context, msg Message) error
	Subscribe(handler func(Message)) error
	Close() error
}

// redisBus publishes and subscribes on a single pub/sub channel. Subscribe
// runs a reconnecting receiver: an initial/transient subscription failure is
// reported and retried with bounded exponential backoff instead of leaving a
// silently dead channel.
type redisBus struct {
	client  *goredis.Client
	channel string

	mu         sync.Mutex
	subscribed bool
	closed     bool
	pubsub     *goredis.PubSub
	cancel     context.CancelFunc
	done       chan struct{}
	closeOnce  sync.Once
	closeErr   error
}

// NewRedisBus builds the redis pub/sub bus.
func NewRedisBus(client *goredis.Client, channel string) Bus {
	channel = strings.TrimSpace(channel)
	if channel == "" {
		channel = defaultRedisBusChannel
	}
	return &redisBus{client: client, channel: channel}
}

func (b *redisBus) Publish(ctx context.Context, msg Message) error {
	if b == nil || b.client == nil {
		return errors.New("websocket: redis bus unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultBusPublishTimeout)
		defer cancel()
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return b.client.Publish(ctx, b.channel, payload).Err()
}

func (b *redisBus) Subscribe(handler func(Message)) error {
	if b == nil {
		return errors.New("websocket: redis bus unavailable")
	}
	if handler == nil {
		return errors.New("websocket: bus handler is nil")
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("websocket: bus closed")
	}
	if b.subscribed {
		b.mu.Unlock()
		return errors.New("websocket: bus already subscribed")
	}
	b.subscribed = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	first := make(chan error, 1)
	b.cancel = cancel
	b.done = done
	b.mu.Unlock()

	go b.run(ctx, handler, done, first)
	return <-first
}

// openSubscription creates a fresh PubSub and waits for the subscription
// acknowledgement so authentication/dial/subscription errors are observable.
func (b *redisBus) openSubscription(ctx context.Context, handler func(Message)) (*goredis.PubSub, error) {
	if b.client == nil {
		return nil, errors.New("websocket: nil redis client")
	}
	connectCtx, cancel := context.WithTimeout(ctx, defaultBusConnectTimeout)
	defer cancel()
	ps := b.client.Subscribe(connectCtx)
	if err := ps.Subscribe(connectCtx, b.channel); err != nil {
		_ = ps.Close()
		return nil, err
	}
	for {
		msg, err := ps.Receive(connectCtx)
		if err != nil {
			_ = ps.Close()
			return nil, err
		}
		switch m := msg.(type) {
		case *goredis.Subscription:
			if m.Kind == "subscribe" && m.Channel == b.channel {
				return ps, nil
			}
		case *goredis.Message:
			// Preserve a message that raced with the acknowledgement.
			b.dispatch(handler, m)
		case *goredis.Pong:
		}
	}
}

func (b *redisBus) run(ctx context.Context, handler func(Message), done chan struct{}, first chan<- error) {
	defer close(done)
	firstPending := true
	notifyFirst := func(err error) {
		if !firstPending {
			return
		}
		firstPending = false
		first <- err
	}
	backoff := defaultBusReconnectMin
	for {
		if ctx.Err() != nil {
			notifyFirst(errors.New("websocket: bus closed"))
			return
		}
		ps, err := b.openSubscription(ctx, handler)
		if err != nil {
			if ctx.Err() != nil {
				notifyFirst(errors.New("websocket: bus closed"))
				return
			}
			logger.Warn("websocket: redis bus subscribe failed; retrying",
				zap.String("channel", b.channel),
				zap.Duration("retry_in", backoff),
				zap.Error(err))
			notifyFirst(err)
			if !sleepBusBackoff(ctx, backoff) {
				return
			}
			backoff = nextBusBackoff(backoff)
			continue
		}
		b.mu.Lock()
		if b.closed || ctx.Err() != nil {
			b.mu.Unlock()
			_ = ps.Close()
			notifyFirst(errors.New("websocket: bus closed"))
			return
		}
		b.pubsub = ps
		b.mu.Unlock()
		notifyFirst(nil)
		backoff = defaultBusReconnectMin
		b.consume(ctx, ps, handler)
		b.mu.Lock()
		owned := b.pubsub == ps
		if owned {
			b.pubsub = nil
		}
		b.mu.Unlock()
		if owned {
			_ = ps.Close()
		}
		if ctx.Err() != nil {
			return
		}
		logger.Warn("websocket: redis bus subscription lost; reconnecting",
			zap.String("channel", b.channel),
			zap.Duration("retry_in", backoff))
		if !sleepBusBackoff(ctx, backoff) {
			return
		}
		backoff = nextBusBackoff(backoff)
	}
}

func (b *redisBus) consume(ctx context.Context, ps *goredis.PubSub, handler func(Message)) {
	ch := ps.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			b.dispatch(handler, msg)
		}
	}
}

func (b *redisBus) dispatch(handler func(Message), msg *goredis.Message) {
	if handler == nil || msg == nil {
		return
	}
	var m Message
	if err := json.Unmarshal([]byte(msg.Payload), &m); err == nil {
		handler(m)
	}
}

func sleepBusBackoff(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func nextBusBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > defaultBusReconnectMax {
		return defaultBusReconnectMax
	}
	return d
}

// Close cancels the subscription/reconnect loop, closes the current PubSub,
// and waits for the receiver goroutine to exit so no background dial/receive
// work outlives shutdown.
func (b *redisBus) Close() error {
	if b == nil {
		return nil
	}
	b.closeOnce.Do(func() {
		b.mu.Lock()
		b.closed = true
		ps, cancel, done := b.pubsub, b.cancel, b.done
		b.pubsub = nil
		b.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if ps != nil {
			b.closeErr = ps.Close()
		}
		if done != nil {
			select {
			case <-done:
			case <-time.After(defaultBusCloseTimeout):
				b.closeErr = errors.Join(b.closeErr, errors.New("websocket: bus close timed out"))
			}
		}
	})
	return b.closeErr
}
