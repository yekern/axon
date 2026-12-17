package tracing

import (
	"context"
	"errors"
	"net/http"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/yekern/axon/logger"
)

// OnHTTPClient wraps c's transport with a tracing RoundTripper that records a
// client span and injects W3C traceparent (and request-id when present in ctx)
// on outgoing requests. It is a no-op when tracing is disabled.
func OnHTTPClient(c *http.Client) {
	if c == nil || !Enabled() {
		return
	}
	if _, ok := c.Transport.(*tracedTransport); ok {
		return
	}
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Transport = &tracedTransport{base: base, tracer: Tracer(), propagator: Propagator()}
}

type tracedTransport struct {
	base       http.RoundTripper
	tracer     trace.Tracer
	propagator propagation.TextMapPropagator
}

// CloseIdleConnections forwards to the wrapped transport so http.Client
// shutdown hooks still release idle connections when tracing is enabled.
func (t *tracedTransport) CloseIdleConnections() {
	if t == nil || t.base == nil {
		return
	}
	if ci, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		ci.CloseIdleConnections()
	}
}

func (t *tracedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, errors.New("tracing: nil http request")
	}
	ctx := req.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	host, path := "", ""
	if req.URL != nil {
		host, path = req.URL.Host, req.URL.Path
	}
	attrs := []attribute.KeyValue{
		attribute.String("http.request.method", req.Method),
		attribute.String("server.address", host),
		attribute.String("url.path", path),
	}
	if rid := logger.FromRequestID(ctx); rid != "" {
		attrs = append(attrs, attribute.String("request_id", rid))
	}
	tr := t.tracer
	if tr == nil {
		tr = Tracer()
	}
	prop := t.propagator
	if prop == nil {
		prop = Propagator()
	}
	ctx, span := tr.Start(ctx, "HTTP "+req.Method,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attrs...))
	defer span.End()

	outReq := req.Clone(ctx)
	if outReq.Header == nil {
		outReq.Header = make(http.Header)
	}
	prop.Inject(ctx, propagation.HeaderCarrier(outReq.Header))
	if rid := logger.FromRequestID(ctx); rid != "" && outReq.Header.Get("X-Request-ID") == "" {
		outReq.Header.Set("X-Request-ID", rid)
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(outReq)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}
	if resp != nil {
		span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
		if resp.StatusCode >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, resp.Status)
		}
	}
	return resp, err
}
