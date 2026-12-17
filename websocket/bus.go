package websocket

import (
	"context"
	"encoding/json"

	goredis "github.com/redis/go-redis/v9"
)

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
	pubsub  *goredis.PubSub
}

// NewRedisBus builds the redis pub/sub bus.
func NewRedisBus(client *goredis.Client, channel string) Bus {
	return &redisBus{client: client, channel: channel}
}

func (b *redisBus) Publish(ctx context.Context, msg Message) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return b.client.Publish(ctx, b.channel, payload).Err()
}

func (b *redisBus) Subscribe(handler func(Message)) error {
	b.pubsub = b.client.Subscribe(context.Background(), b.channel)
	go func() {
		for msg := range b.pubsub.Channel() {
			var m Message
			if err := json.Unmarshal([]byte(msg.Payload), &m); err == nil {
				handler(m)
			}
		}
	}()
	return nil
}

func (b *redisBus) Close() error {
	if b.pubsub != nil {
		return b.pubsub.Close()
	}
	return nil
}
