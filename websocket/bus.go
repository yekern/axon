package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

const (
	defaultRedisBusChannel = "axon:ws:bus"
	defaultBusCloseTimeout = 2 * time.Second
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

// redisBus publishes and subscribes on a single pub/sub channel.
type redisBus struct {
	client  *goredis.Client
	channel string

	mu        sync.Mutex
	pubsub    *goredis.PubSub
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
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
	b.mu.Lock()
	if b.pubsub != nil {
		b.mu.Unlock()
		return errors.New("websocket: bus already subscribed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	ps := b.client.Subscribe(ctx, b.channel)
	done := make(chan struct{})
	b.pubsub = ps
	b.cancel = cancel
	b.done = done
	b.mu.Unlock()

	go func() {
		defer close(done)
		for msg := range ps.Channel() {
			var m Message
			if err := json.Unmarshal([]byte(msg.Payload), &m); err == nil {
				handler(m)
			}
		}
	}()
	return nil
}

// Close cancels the subscription, closes the PubSub, and waits for the receive
// goroutine to exit so no background dial/receive work outlives shutdown.
func (b *redisBus) Close() error {
	b.closeOnce.Do(func() {
		b.mu.Lock()
		ps, cancel, done := b.pubsub, b.cancel, b.done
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
