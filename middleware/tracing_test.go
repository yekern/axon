package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
)

func TestTracingMiddleware(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		otel.SetTracerProvider(noop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})

	r := router.NewRouter("")
	r.Use(middleware.Recovery(), middleware.RequestID(), middleware.Tracing())
	r.GET("/hello/:id", func(c *router.Context) { c.String(http.StatusOK, "ok") })
	r.GET("/fail", func(c *router.Context) { c.String(http.StatusInternalServerError, "boom") })
	r.GET("/panic", func(c *router.Context) { panic("boom") })
	r.Fallback(func(c *router.Context) { c.String(http.StatusNotFound, "nf") })

	upstreamTraceID := "4bf92f3577b34da6a3ce929d0e0e4736"
	upstreamSpanID := "00f067aa0ba902b7"
	req := httptest.NewRequest(http.MethodGet, "/hello/42", nil)
	req.Header.Set("traceparent", "00-"+upstreamTraceID+"-"+upstreamSpanID+"-01")
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	reqID := w.Header().Get("X-Request-ID")
	if reqID == "" {
		t.Fatal("missing request id")
	}

	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans = %+v", spans)
	}
	s := spans[0]
	if s.Name != "GET /hello/:id" || s.SpanKind != trace.SpanKindServer {
		t.Fatalf("span = %+v", s)
	}
	if s.SpanContext.TraceID().String() != upstreamTraceID {
		t.Fatalf("trace id = %s, want %s", s.SpanContext.TraceID(), upstreamTraceID)
	}
	if s.Parent.SpanID().String() != upstreamSpanID {
		t.Fatalf("parent span id = %s, want %s", s.Parent.SpanID(), upstreamSpanID)
	}
	attrs := map[string]string{}
	for _, kv := range s.Attributes {
		attrs[string(kv.Key)] = kv.Value.Emit()
	}
	if attrs["http.request.method"] != http.MethodGet || attrs["url.path"] != "/hello/42" || attrs["http.route"] != "/hello/:id" {
		t.Errorf("attrs = %v", attrs)
	}
	if attrs["request_id"] != reqID || attrs["http.response.status_code"] != "200" {
		t.Errorf("attrs = %v (reqID=%q)", attrs, reqID)
	}

	// 5xx marks the span status as Error.
	w = httptest.NewRecorder()
	r.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/fail", nil))
	spans = exp.GetSpans()
	var failSpan *tracetest.SpanStub
	for i := range spans {
		if spans[i].Name == "GET /fail" {
			failSpan = &spans[i]
		}
	}
	if failSpan == nil {
		t.Fatalf("no /fail span in %+v", spans)
	}
	if failSpan.Status.Code != codes.Error {
		t.Fatalf("fail span status = %v, want Error", failSpan.Status.Code)
	}
	var gotStatus string
	for _, kv := range failSpan.Attributes {
		if string(kv.Key) == "http.response.status_code" {
			gotStatus = kv.Value.Emit()
		}
	}
	if gotStatus != "500" {
		t.Fatalf("status attr = %q", gotStatus)
	}

	// Panic path: Recovery handles it outside Tracing, but the span must still
	// record status 500 + Error before ending and re-panicking.
	w = httptest.NewRecorder()
	r.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/panic", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", w.Code)
	}
	spans = exp.GetSpans()
	var panicSpan *tracetest.SpanStub
	for i := range spans {
		if spans[i].Name == "GET /panic" {
			panicSpan = &spans[i]
		}
	}
	if panicSpan == nil {
		t.Fatalf("no /panic span in %+v", spans)
	}
	if panicSpan.Status.Code != codes.Error {
		t.Fatalf("panic span status = %v, want Error", panicSpan.Status.Code)
	}
	gotStatus = ""
	for _, kv := range panicSpan.Attributes {
		if string(kv.Key) == "http.response.status_code" {
			gotStatus = kv.Value.Emit()
		}
	}
	if gotStatus != "500" {
		t.Fatalf("panic status attr = %q, want 500", gotStatus)
	}

	// Fallback (NoRoute): span name stays low-cardinality (method only) while
	// url.path carries the raw path.
	w = httptest.NewRecorder()
	r.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/missing/uuid-123", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("fallback status = %d, want 404", w.Code)
	}
	spans = exp.GetSpans()
	var fbSpan *tracetest.SpanStub
	for i := range spans {
		if spans[i].SpanKind == trace.SpanKindServer && spans[i].Name == "GET" {
			fbSpan = &spans[i]
		}
	}
	if fbSpan == nil {
		t.Fatalf("no fallback span in %+v", spans)
	}
	gotPath := ""
	for _, kv := range fbSpan.Attributes {
		if string(kv.Key) == "url.path" {
			gotPath = kv.Value.Emit()
		}
	}
	if gotPath != "/missing/uuid-123" {
		t.Fatalf("fallback url.path = %q", gotPath)
	}
}
