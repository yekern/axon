package tracing

import (
	"context"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/queue"
)

// OnQueue wraps q with publish/consume spans and W3C traceparent propagation
// through queue message headers. It is a no-op when tracing is disabled.
func OnQueue(q queue.Queue) queue.Queue {
	if q == nil || !Enabled() {
		return q
	}
	if _, ok := q.(*tracedQueue); ok {
		return q
	}
	return &tracedQueue{next: q, tracer: Tracer(), propagator: Propagator()}
}

type tracedQueue struct {
	next       queue.Queue
	tracer     trace.Tracer
	propagator propagation.TextMapPropagator
}

func (q *tracedQueue) Publish(ctx context.Context, topic string, msg *queue.Message, opts ...queue.PublishOption) error {
	if ctx == nil {
		ctx = context.Background()
	}
	attrs := []attribute.KeyValue{
		attribute.String("messaging.system", "axon"),
		attribute.String("messaging.operation", "publish"),
		attribute.String("messaging.destination.name", topic),
	}
	if msg != nil && msg.ID != "" {
		attrs = append(attrs, attribute.String("messaging.message.id", msg.ID))
	}
	tr := q.tracer
	if tr == nil {
		tr = Tracer()
	}
	prop := q.propagator
	if prop == nil {
		prop = Propagator()
	}
	ctx, span := tr.Start(ctx, "queue.publish",
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(attrs...))
	defer span.End()

	if msg != nil {
		cloned := *msg
		cloned.Headers = make(map[string]string, len(msg.Headers)+2)
		for k, v := range msg.Headers {
			cloned.Headers[k] = v
		}
		prop.Inject(ctx, propagation.MapCarrier(cloned.Headers))
		if rid := logger.FromRequestID(ctx); rid != "" && cloned.Headers["X-Request-ID"] == "" {
			cloned.Headers["X-Request-ID"] = rid
		}
		msg = &cloned
	}
	err := q.next.Publish(ctx, topic, msg, opts...)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}

func (q *tracedQueue) Consume(ctx context.Context, topic, group string, handler queue.Handler, opts ...queue.ConsumeOption) error {
	if handler == nil {
		return q.next.Consume(ctx, topic, group, nil, opts...)
	}
	wrapped := func(hctx context.Context, msg *queue.Message) error {
		if hctx == nil {
			hctx = context.Background()
		}
		var requestID string
		prop := q.propagator
		if prop == nil {
			prop = Propagator()
		}
		tr := q.tracer
		if tr == nil {
			tr = Tracer()
		}
		if msg != nil && len(msg.Headers) > 0 {
			hctx = prop.Extract(hctx, propagation.MapCarrier(msg.Headers))
			requestID = headerValue(msg.Headers, "X-Request-ID")
			if requestID != "" {
				hctx = logger.WithRequestID(hctx, requestID)
			}
		}
		attrs := []attribute.KeyValue{
			attribute.String("messaging.system", "axon"),
			attribute.String("messaging.operation", "process"),
			attribute.String("messaging.destination.name", topic),
			attribute.String("messaging.consumer.group.name", group),
		}
		if requestID != "" {
			attrs = append(attrs, attribute.String("request_id", requestID))
		}
		if msg != nil {
			if msg.ID != "" {
				attrs = append(attrs, attribute.String("messaging.message.id", msg.ID))
			}
			attrs = append(attrs, attribute.Int("messaging.message.attempts", msg.Attempts))
		}
		hctx, span := tr.Start(hctx, "queue.consume",
			trace.WithSpanKind(trace.SpanKindConsumer),
			trace.WithAttributes(attrs...))
		defer func() {
			if p := recover(); p != nil {
				perr := fmt.Errorf("panic: %v", p)
				span.RecordError(perr)
				span.SetStatus(codes.Error, perr.Error())
				span.End()
				panic(p)
			}
		}()
		err := handler(hctx, msg)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
		return err
	}
	return q.next.Consume(ctx, topic, group, wrapped, opts...)
}

func (q *tracedQueue) Close() error { return q.next.Close() }

func (q *tracedQueue) Probe(ctx context.Context) error {
	if p, ok := q.next.(queue.Prober); ok {
		return p.Probe(ctx)
	}
	return nil
}

func headerValue(headers map[string]string, key string) string {
	if v := headers[key]; v != "" {
		return v
	}
	for k, v := range headers {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}
