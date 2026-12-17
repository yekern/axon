package logger

import (
	"context"

	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
)

type requestIDCtxKey struct{}
type loggerCtxKey struct{}

// WithLogger attaches an Application logger to ctx. Framework request
// middleware and worker contexts use this so log lines from concurrently
// running Applications reach their own sink.
func WithLogger(ctx context.Context, l *zap.Logger) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if l == nil {
		return ctx
	}
	return context.WithValue(ctx, loggerCtxKey{}, l)
}

// LoggerFromContext returns the logger attached to ctx, or nil.
func LoggerFromContext(ctx context.Context) *zap.Logger {
	if ctx == nil {
		return nil
	}
	if l, ok := ctx.Value(loggerCtxKey{}).(*zap.Logger); ok {
		return l
	}
	return nil
}

// WithRequestID attaches a request id to ctx for cross-line log correlation.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDCtxKey{}, id)
}

// FromRequestID returns the request id attached to ctx, or "".
func FromRequestID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id, ok := ctx.Value(requestIDCtxKey{}).(string); ok {
		return id
	}
	return ""
}

// WithContext returns a logger carrying the request id and the OTel trace id
// (when a span is active in ctx) from ctx. It never returns nil.
func WithContext(ctx context.Context) *zap.Logger {
	l := LoggerFromContext(ctx)
	if l == nil {
		l = L()
	}
	if ctx == nil {
		return l
	}
	fields := make([]zap.Field, 0, 2)
	if id := FromRequestID(ctx); id != "" {
		fields = append(fields, zap.String("request_id", id))
	}
	if sc := trace.SpanContextFromContext(ctx); sc.TraceID().IsValid() {
		fields = append(fields, zap.String("trace_id", sc.TraceID().String()))
	}
	if len(fields) == 0 {
		return l
	}
	return l.With(fields...)
}
