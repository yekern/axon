package middleware

import (
	"net/http"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/tracing"
)

// Tracing wraps each HTTP request in a server span. It extracts an incoming
// W3C traceparent, attaches the request_id from the RequestID middleware to the
// span, updates the request context so logs carry trace_id, and records the
// final status code. Register after RequestID when tracing is enabled.
func Tracing() router.MiddlewareFunc {
	return func(c *router.Context) {
		ctx := c.Request.Context()
		ctx = tracing.Propagator().Extract(ctx, propagation.HeaderCarrier(c.Request.Header))
		route := c.FullPath()
		attrs := []attribute.KeyValue{
			attribute.String("http.request.method", c.Request.Method),
			attribute.String("url.path", c.Request.URL.Path),
		}
		if host := c.Request.Host; host != "" {
			attrs = append(attrs, attribute.String("server.address", host))
		}
		if route != "" {
			attrs = append(attrs, attribute.String("http.route", route))
		}
		if rid := logger.FromRequestID(ctx); rid != "" {
			attrs = append(attrs, attribute.String("request_id", rid))
		}
		name := c.Request.Method
		if route != "" {
			name += " " + route
		}
		// Unmatched routes (e.g. Fallback/NoRoute) keep the method-only span
		// name so raw paths cannot explode label cardinality; url.path still
		// carries the full path attribute.
		ctx, span := tracing.TracerFromContext(ctx).Start(ctx, name,
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attrs...))
		defer func() {
			if p := recover(); p != nil {
				span.SetAttributes(attribute.Int("http.response.status_code", http.StatusInternalServerError))
				span.SetStatus(codes.Error, "panic")
				span.End()
				panic(p)
			}
			status := c.Writer.Status()
			span.SetAttributes(attribute.Int("http.response.status_code", status))
			if status >= http.StatusInternalServerError {
				span.SetStatus(codes.Error, http.StatusText(status))
			}
			span.End()
		}()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}
