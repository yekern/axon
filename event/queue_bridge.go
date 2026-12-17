package event

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/queue"
)

// envelope is the wire format of a bridged event: a `type` discriminator plus
// the raw event payload, so the consumer can reconstruct the concrete Event.
type envelope struct {
	Type      string            `json:"type"`
	Payload   json.RawMessage   `json:"payload"`
	ID        string            `json:"id,omitempty"`
	Timestamp time.Time         `json:"timestamp,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

// Delivery carries the queue message metadata associated with an event
// replayed through the queue bridge. Handlers can retrieve it from the
// context with DeliveryFromContext.
type Delivery struct {
	ID         string
	EnvelopeID string
	Timestamp  time.Time
	Headers    map[string]string
	Attempts   int
}

type deliveryContextKey struct{}

// DeliveryFromContext returns the queue delivery metadata attached by Consume.
// The returned Headers map is a defensive copy.
func DeliveryFromContext(ctx context.Context) (Delivery, bool) {
	if ctx == nil {
		return Delivery{}, false
	}
	d, ok := ctx.Value(deliveryContextKey{}).(Delivery)
	if !ok {
		return Delivery{}, false
	}
	d.Headers = cloneHeaders(d.Headers)
	return d, true
}

// MessageMetaFromContext is an alias for DeliveryFromContext.
func MessageMetaFromContext(ctx context.Context) (Delivery, bool) {
	return DeliveryFromContext(ctx)
}

func withDelivery(ctx context.Context, d Delivery) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	d.Headers = cloneHeaders(d.Headers)
	return context.WithValue(ctx, deliveryContextKey{}, d)
}

func cloneHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// EmitQueue serializes the event and publishes it to the bridged topic; the
// consuming side (Consume) deserializes by `type` and re-emits locally.
// Message.ID is unique per emission (UUID), usable as a dedup key by consumers;
// broker redelivery preserves the same ID.
func (d *Dispatcher) EmitQueue(ctx context.Context, e Event) error {
	if e == nil {
		return errors.New("event: nil event")
	}
	q, topic := d.queueBridge()
	if q == nil {
		return errors.New("event: queue bridge not configured (WithQueue)")
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("event: marshal payload: %w", err)
	}
	msgID := uuid.NewString()
	now := time.Now()
	body, err := json.Marshal(envelope{
		Type:      e.Name(),
		Payload:   payload,
		ID:        msgID,
		Timestamp: now,
	})
	if err != nil {
		return fmt.Errorf("event: marshal envelope: %w", err)
	}
	return q.Publish(ctx, topic, &queue.Message{
		ID:        msgID,
		Body:      body,
		Timestamp: now,
	})
}

// Consume replays bridged events from the topic: each message is decoded by
// its `type` and re-emitted locally. An unknown type returns an error, so the
// queue's retry/dead-letter policy routes it to <topic>.dlq — not dropped.
func (d *Dispatcher) Consume(ctx context.Context, group string, opts ...queue.ConsumeOption) error {
	q, topic := d.queueBridge()
	if q == nil {
		return errors.New("event: queue bridge not configured (WithQueue)")
	}
	return q.Consume(ctx, topic, group, func(ctx context.Context, msg *queue.Message) error {
		var env envelope
		if err := json.Unmarshal(msg.Body, &env); err != nil {
			logger.WithContext(ctx).Error("event: decode envelope failed", zap.Error(err))
			return fmt.Errorf("event: decode envelope: %w", err)
		}
		ctor, ok := d.lookup(env.Type)
		if !ok {
			logger.WithContext(ctx).Error("event: unknown type", zap.String("type", env.Type))
			return fmt.Errorf("event: unknown type %q", env.Type)
		}
		e := ctor()
		if err := json.Unmarshal(env.Payload, e); err != nil {
			return fmt.Errorf("event: decode payload %q: %w", env.Type, err)
		}
		delivery := Delivery{EnvelopeID: env.ID}
		if msg != nil {
			delivery.ID = msg.ID
			delivery.Timestamp = msg.Timestamp
			delivery.Headers = cloneHeaders(msg.Headers)
			delivery.Attempts = msg.Attempts
		}
		if delivery.ID == "" {
			delivery.ID = env.ID
		}
		if delivery.Timestamp.IsZero() {
			delivery.Timestamp = env.Timestamp
		}
		for k, v := range env.Headers {
			if _, ok := delivery.Headers[k]; !ok {
				if delivery.Headers == nil {
					delivery.Headers = make(map[string]string)
				}
				delivery.Headers[k] = v
			}
		}
		return d.Emit(withDelivery(ctx, delivery), e)
	}, opts...)
}

func (d *Dispatcher) lookup(name string) (func() Event, bool) {
	d.mu.RLock()
	ctor, ok := d.registry[name]
	d.mu.RUnlock()
	return ctor, ok
}
