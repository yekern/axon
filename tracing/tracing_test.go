package tracing

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/queue"
)

// keepExporter keeps exported spans across TracerProvider.Shutdown (the stock
// InMemoryExporter clears them on Shutdown).
type keepExporter struct {
	*tracetest.InMemoryExporter
}

func (keepExporter) Shutdown(context.Context) error { return nil }

// withMemoryExporter swaps the OTLP exporter seam for an in-memory exporter.
func withMemoryExporter(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	kept := keepExporter{exp}
	prev := newSpanExporter
	newSpanExporter = func(context.Context, string, bool) (sdktrace.SpanExporter, error) {
		return kept, nil
	}
	t.Cleanup(func() { newSpanExporter = prev })
	return exp
}

func attrValue(attrs []attribute.KeyValue, key string) (attribute.Value, bool) {
	for _, kv := range attrs {
		if string(kv.Key) == key {
			return kv.Value, true
		}
	}
	return attribute.Value{}, false
}

func findSpan(spans []tracetest.SpanStub, name string) (tracetest.SpanStub, bool) {
	for _, s := range spans {
		if s.Name == name {
			return s, true
		}
	}
	return tracetest.SpanStub{}, false
}

func TestInit(t *testing.T) {
	exp := withMemoryExporter(t)

	// Disabled Init stays no-op and never builds an exporter.
	expCalls := 0
	prev := newSpanExporter
	newSpanExporter = func(context.Context, string, bool) (sdktrace.SpanExporter, error) {
		expCalls++
		return keepExporter{exp}, nil
	}
	shutdown, err := Init(config.TracingConfig{Enabled: false, SampleRatio: 2})
	if err != nil || shutdown == nil {
		t.Fatalf("disabled Init err=%v shutdownNil=%v", err, shutdown == nil)
	}
	shutdown()
	if Enabled() {
		t.Fatal("disabled Init must leave tracing disabled")
	}
	if expCalls != 0 {
		t.Fatalf("disabled Init built %d exporters", expCalls)
	}
	newSpanExporter = prev

	// Invalid sample ratios (including NaN) fail before creating an exporter.
	for _, ratio := range []float64{-0.1, 1.1, math.NaN()} {
		if _, err := Init(config.TracingConfig{Enabled: true, SampleRatio: ratio}); err == nil {
			t.Fatalf("ratio %v should fail", ratio)
		}
	}

	// Enabled Init installs the provider, export and W3C propagator.
	shutdown, err = Init(config.TracingConfig{
		Enabled:     true,
		Endpoint:    "collector:4317",
		ServiceName: "svc-test",
		SampleRatio: 1,
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if !Enabled() {
		t.Fatal("Enabled() should be true after Init")
	}
	ctx := logger.WithRequestID(context.Background(), "req-1")
	ctx, span := Tracer().Start(ctx, "unit-span",
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(attribute.String("k", "v")))
	traceID := span.SpanContext().TraceID().String()
	span.End()
	shutdown()
	if Enabled() {
		t.Fatal("Enabled() should be false after shutdown")
	}

	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("exported %d spans, want 1", len(spans))
	}
	s := spans[0]
	if s.Name != "unit-span" || s.SpanKind != trace.SpanKindInternal {
		t.Fatalf("span = %+v", s)
	}
	if s.SpanContext.TraceID().String() != traceID || len(traceID) != 32 {
		t.Fatalf("trace id = %q (span %s)", traceID, s.SpanContext.TraceID())
	}
	if v, ok := attrValue(s.Attributes, "k"); !ok || v.AsString() != "v" {
		t.Fatalf("attribute k = %v, %v", v, ok)
	}
	if s.Resource == nil {
		t.Fatal("span missing resource")
	}
	if v, ok := attrValue(s.Resource.Attributes(), "service.name"); !ok || v.AsString() != "svc-test" {
		t.Fatalf("resource service.name = %v, %v", v, ok)
	}

	// Overlapping Init: the old provider is flushed/replaced, but its stale
	// shutdown must not disable or clobber the newer provider.
	exp1 := tracetest.NewInMemoryExporter()
	exp2 := tracetest.NewInMemoryExporter()
	var calls atomic.Int32
	base := newSpanExporter
	newSpanExporter = func(context.Context, string, bool) (sdktrace.SpanExporter, error) {
		if calls.Add(1) == 1 {
			return keepExporter{exp1}, nil
		}
		return keepExporter{exp2}, nil
	}
	defer func() { newSpanExporter = base }()
	shutdown1, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 1, ServiceName: "svc-1"})
	if err != nil {
		t.Fatalf("Init 1: %v", err)
	}
	_, s1 := Tracer().Start(context.Background(), "old-span")
	s1.End()
	shutdown2, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 1, ServiceName: "svc-2"})
	if err != nil {
		t.Fatalf("Init 2: %v", err)
	}
	shutdown1()
	if !Enabled() {
		t.Fatal("stale shutdown disabled the active provider")
	}
	_, s2 := Tracer().Start(context.Background(), "new-span-1")
	s2.End()
	_, s3 := Tracer().Start(context.Background(), "new-span-2")
	s3.End()
	shutdown2()
	if Enabled() {
		t.Fatal("shutdown of active provider must disable tracing")
	}
	if got := exp1.GetSpans(); len(got) != 1 || got[0].Name != "old-span" {
		t.Fatalf("old provider spans = %+v", got)
	}
	newSpans := exp2.GetSpans()
	if len(newSpans) != 2 {
		t.Fatalf("new provider spans = %+v", newSpans)
	}
	for _, sp := range newSpans {
		if sp.Name != "new-span-1" && sp.Name != "new-span-2" {
			t.Fatalf("unexpected new span %q", sp.Name)
		}
	}
}

func TestSnapshotRestoreOwnership(t *testing.T) {
	expOld := tracetest.NewInMemoryExporter()
	expNew := tracetest.NewInMemoryExporter()
	var calls atomic.Int32
	prev := newSpanExporter
	newSpanExporter = func(context.Context, string, bool) (sdktrace.SpanExporter, error) {
		if calls.Add(1) == 1 {
			return keepExporter{expOld}, nil
		}
		return keepExporter{expNew}, nil
	}
	defer func() { newSpanExporter = prev }()

	shutdownOld, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 1, ServiceName: "old"})
	if err != nil {
		t.Fatalf("Init old: %v", err)
	}
	snap := Snapshot()
	shutdownNew, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 1, ServiceName: "new"})
	if err != nil {
		t.Fatalf("Init new: %v", err)
	}
	Restore(snap)
	if !Enabled() {
		t.Fatal("Restore disabled previous provider")
	}
	_, restored := Tracer().Start(context.Background(), "restored")
	restored.End()
	shutdownNew() // stale shutdown must not clobber restored provider
	if !Enabled() {
		t.Fatal("stale shutdown disabled restored provider")
	}
	shutdownOld()
	if Enabled() {
		t.Fatal("active provider shutdown must disable tracing")
	}
	if got := expOld.GetSpans(); len(got) != 1 || got[0].Name != "restored" {
		t.Fatalf("restored provider spans = %+v", got)
	}
	// Restoring a snapshot whose provider was already shut down is refused.
	Restore(snap)
	if Enabled() {
		t.Fatal("Restore resurrected a closed provider")
	}
}

func TestDisabledInitKeepsExistingProvider(t *testing.T) {
	exp := withMemoryExporter(t)
	shutdown, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 1, ServiceName: "keep"})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	noopShutdown, err := Init(config.TracingConfig{Enabled: false, SampleRatio: 2})
	if err != nil {
		t.Fatalf("disabled Init: %v", err)
	}
	noopShutdown()
	if !Enabled() {
		t.Fatal("disabled Init disabled an existing provider")
	}
	_, span := Tracer().Start(context.Background(), "kept")
	span.End()
	shutdown()
	if !strings.Contains(strings.Join(spanNames(exp.GetSpans()), ","), "kept") {
		t.Fatalf("existing provider stopped recording after disabled Init: %+v", exp.GetSpans())
	}
}

func TestInitFailureKeepsExistingProvider(t *testing.T) {
	exp := withMemoryExporter(t)
	shutdown, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 1, ServiceName: "keep-fail"})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	prev := newSpanExporter
	newSpanExporter = func(context.Context, string, bool) (sdktrace.SpanExporter, error) {
		return nil, errors.New("exporter unavailable")
	}
	_, err = Init(config.TracingConfig{Enabled: true, SampleRatio: 1, ServiceName: "bad"})
	newSpanExporter = prev
	if err == nil {
		t.Fatal("Init with failing exporter should error")
	}
	if !Enabled() {
		t.Fatal("failed Init disabled existing provider")
	}
	_, span := Tracer().Start(context.Background(), "after-failure")
	span.End()
	shutdown()
	if got := exp.GetSpans(); len(got) != 1 || got[0].Name != "after-failure" {
		t.Fatalf("existing provider spans after failed Init = %+v", got)
	}
}

func spanNames(spans []tracetest.SpanStub) []string {
	out := make([]string, len(spans))
	for i := range spans {
		out[i] = spans[i].Name
	}
	return out
}

func TestDisabled(t *testing.T) {
	shutdown, err := Init(config.TracingConfig{Enabled: false})
	if err != nil {
		t.Fatalf("Init disabled: %v", err)
	}
	defer shutdown()
	if Enabled() {
		t.Fatal("Enabled() must be false")
	}

	_, span := Tracer().Start(context.Background(), "noop")
	if span.IsRecording() {
		t.Fatal("disabled tracer must not record spans")
	}
	span.End()

	// Hooks are no-ops and leave their targets untouched.
	base := &http.Transport{}
	client := &http.Client{Transport: base}
	OnHTTPClient(client)
	if client.Transport != base {
		t.Fatal("disabled OnHTTPClient replaced the transport")
	}

	fq := &fakeQueue{}
	if got := OnQueue(fq); got != queue.Queue(fq) {
		t.Fatalf("disabled OnQueue wrapped the queue: %T", got)
	}

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm open: %v", err)
	}
	OnGorm(db)
	if db.Callback().Create().Get(gormCallbackPrefix+"create:before") != nil {
		t.Fatal("disabled OnGorm registered callbacks")
	}

	// Nil targets are safe.
	OnGorm(nil)
	OnHTTPClient(nil)
	if OnQueue(nil) != nil {
		t.Fatal("OnQueue(nil) should return nil")
	}
}

func TestSample(t *testing.T) {
	t.Run("ratio 0 drops", func(t *testing.T) {
		exp := withMemoryExporter(t)
		shutdown, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 0, ServiceName: "s"})
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		_, span := Tracer().Start(context.Background(), "dropped")
		if span.IsRecording() {
			t.Fatal("ratio 0 span should not be recording")
		}
		span.End()
		shutdown()
		if got := len(exp.GetSpans()); got != 0 {
			t.Fatalf("ratio 0 exported %d spans, want 0", got)
		}
	})

	t.Run("ratio 1 samples", func(t *testing.T) {
		exp := withMemoryExporter(t)
		shutdown, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 1, ServiceName: "s"})
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		_, span := Tracer().Start(context.Background(), "kept")
		span.End()
		shutdown()
		if got := len(exp.GetSpans()); got != 1 {
			t.Fatalf("ratio 1 exported %d spans, want 1", got)
		}
	})

	t.Run("ratio 0.5 deterministic by trace id", func(t *testing.T) {
		exp := withMemoryExporter(t)
		shutdown, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 0.5, ServiceName: "s"})
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		sampledID := trace.TraceID{8: 0x01} // high bit of last 8 bytes clear -> sampled at 0.5
		droppedID := trace.TraceID{8: 0x80} // high bit set -> dropped at 0.5
		parent := func(id trace.TraceID) context.Context {
			return trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
				TraceID:    id,
				SpanID:     trace.SpanID{1},
				TraceFlags: trace.FlagsSampled,
				Remote:     true,
			}))
		}
		_, s1 := Tracer().Start(parent(sampledID), "sampled")
		if !s1.IsRecording() {
			t.Fatal("trace id with high bit clear should be sampled at 0.5")
		}
		s1.End()
		_, s2 := Tracer().Start(parent(droppedID), "dropped")
		if s2.IsRecording() {
			t.Fatal("trace id with high bit set should be dropped at 0.5")
		}
		s2.End()
		shutdown()
		spans := exp.GetSpans()
		if len(spans) != 1 || spans[0].Name != "sampled" || spans[0].SpanContext.TraceID() != sampledID {
			t.Fatalf("spans = %+v", spans)
		}
	})
}

type closeTrackingTransport struct {
	closed bool
}

func (t *closeTrackingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("not used")
}

func (t *closeTrackingTransport) CloseIdleConnections() { t.closed = true }

func TestTracedTransportCloseIdleConnections(t *testing.T) {
	base := &closeTrackingTransport{}
	tr := &tracedTransport{base: base}
	tr.CloseIdleConnections()
	if !base.closed {
		t.Fatal("CloseIdleConnections should forward to the base transport")
	}
}

func TestGormHook(t *testing.T) {
	exp := withMemoryExporter(t)
	shutdown, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 1, ServiceName: "gorm-svc"})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm open: %v", err)
	}
	type tracingRow struct {
		ID   uint `gorm:"primaryKey"`
		Name string
	}
	if err := db.AutoMigrate(&tracingRow{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	OnGorm(db)
	OnGorm(db) // idempotent
	exp.Reset()

	if err := db.WithContext(context.Background()).Create(&tracingRow{Name: "alice"}).Error; err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := db.WithContext(context.Background()).Create(&tracingRow{Name: "bob"}).Error; err != nil {
		t.Fatalf("create 2: %v", err)
	}
	// A panic inside the wrapped SQL callback must still end/export the span
	// with Error status (the wrapper defers finalization).
	panicWrapped := wrapGorm("create", func(*gorm.DB) { panic("boom") })
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("wrapped callback should panic")
			}
		}()
		panicWrapped(&gorm.DB{
			Config:    &gorm.Config{},
			Statement: &gorm.Statement{Context: context.Background()},
		})
	}()
	shutdown()
	spans := exp.GetSpans()
	createSpans := 0
	panicSpans := 0
	for _, s := range spans {
		if s.Name != "gorm.create" {
			continue
		}
		createSpans++
		if s.Status.Code == codes.Error {
			panicSpans++
			continue
		}
		if s.SpanKind != trace.SpanKindClient {
			t.Errorf("kind = %v", s.SpanKind)
		}
		if v, ok := attrValue(s.Attributes, "db.system"); !ok || v.AsString() != "sqlite" {
			t.Errorf("db.system = %v, %v", v, ok)
		}
		if v, ok := attrValue(s.Attributes, "db.statement"); !ok || !strings.Contains(strings.ToUpper(v.AsString()), "INSERT") {
			t.Errorf("db.statement = %v, %v", v, ok)
		}
		if v, ok := attrValue(s.Attributes, "db.rows_affected"); !ok || v.AsInt64() != 1 {
			t.Errorf("db.rows_affected = %v, %v", v, ok)
		}
	}
	if createSpans != 3 {
		t.Fatalf("gorm.create spans = %d, want 3 (2 normal + 1 panic)", createSpans)
	}
	if panicSpans != 1 {
		t.Fatalf("error gorm spans = %d, want 1 panic span", panicSpans)
	}
}

func TestHTTPHook(t *testing.T) {
	exp := withMemoryExporter(t)
	shutdown, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 1, ServiceName: "http-svc"})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	headersCh := make(chan [2]string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headersCh <- [2]string{r.Header.Get("traceparent"), r.Header.Get("X-Request-ID")}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	client := srv.Client()
	OnHTTPClient(client)
	OnHTTPClient(client) // idempotent
	ctx := logger.WithRequestID(context.Background(), "req-http")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/items", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var captured [2]string
	select {
	case captured = <-headersCh:
	case <-time.After(time.Second):
		t.Fatal("server handler did not receive request headers")
	}
	gotTraceparent, gotReqID := captured[0], captured[1]
	shutdown()

	spans := exp.GetSpans()
	span, ok := findSpan(spans, "HTTP GET")
	if !ok {
		t.Fatalf("HTTP GET span not found in %+v", spans)
	}
	if span.SpanKind != trace.SpanKindClient {
		t.Errorf("kind = %v", span.SpanKind)
	}
	tid := span.SpanContext.TraceID().String()
	if !strings.HasPrefix(gotTraceparent, "00-"+tid+"-") {
		t.Errorf("traceparent = %q, want trace id %s", gotTraceparent, tid)
	}
	if gotReqID != "req-http" {
		t.Errorf("X-Request-ID = %q", gotReqID)
	}
	if v, ok := attrValue(span.Attributes, "http.response.status_code"); !ok || v.AsInt64() != http.StatusNoContent {
		t.Errorf("status attr = %v, %v", v, ok)
	}
	if v, ok := attrValue(span.Attributes, "request_id"); !ok || v.AsString() != "req-http" {
		t.Errorf("request_id attr = %v, %v", v, ok)
	}
}

type fakeQueue struct {
	pub          *queue.Message
	pubTopic     string
	consumeTopic string
	consumeGroup string
	handler      queue.Handler
}

func (q *fakeQueue) Publish(_ context.Context, topic string, msg *queue.Message, _ ...queue.PublishOption) error {
	q.pubTopic = topic
	q.pub = msg
	return nil
}

func (q *fakeQueue) Consume(_ context.Context, topic, group string, handler queue.Handler, _ ...queue.ConsumeOption) error {
	q.consumeTopic = topic
	q.consumeGroup = group
	q.handler = handler
	return nil
}

func (q *fakeQueue) Close() error { return nil }

func TestQueueHook(t *testing.T) {
	exp := withMemoryExporter(t)
	shutdown, err := Init(config.TracingConfig{Enabled: true, SampleRatio: 1, ServiceName: "queue-svc"})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	fq := &fakeQueue{}
	wrapped := OnQueue(fq)
	if wrapped == nil || wrapped == queue.Queue(fq) {
		t.Fatal("OnQueue should wrap the queue when enabled")
	}
	if OnQueue(wrapped) != wrapped {
		t.Fatal("OnQueue should not double-wrap")
	}
	ctx := logger.WithRequestID(context.Background(), "req-q")
	orig := &queue.Message{ID: "m1", Body: []byte("x"), Headers: map[string]string{"custom": "v"}}
	if err := wrapped.Publish(ctx, "events", orig); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if fq.pubTopic != "events" || fq.pub == nil {
		t.Fatalf("published topic=%q msg=%v", fq.pubTopic, fq.pub)
	}
	if fq.pub == orig {
		t.Fatal("Publish should clone the message before injecting headers")
	}
	if h := fq.pub.Headers["traceparent"]; h == "" {
		t.Fatal("publish did not inject traceparent into queue headers")
	}
	if fq.pub.Headers["X-Request-ID"] != "req-q" || fq.pub.Headers["custom"] != "v" {
		t.Fatalf("queue headers = %v", fq.pub.Headers)
	}

	sentinel := errors.New("handler failed")
	var consumerTraceID, consumerReqID string
	if err := wrapped.Consume(ctx, "events", "grp", func(hctx context.Context, msg *queue.Message) error {
		consumerTraceID = trace.SpanContextFromContext(hctx).TraceID().String()
		consumerReqID = logger.FromRequestID(hctx)
		return sentinel
	}); err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if fq.consumeTopic != "events" || fq.consumeGroup != "grp" || fq.handler == nil {
		t.Fatalf("consume = %q/%q handler=%v", fq.consumeTopic, fq.consumeGroup, fq.handler != nil)
	}
	if err := fq.handler(context.Background(), fq.pub); !errors.Is(err, sentinel) {
		t.Fatalf("handler err = %v, want sentinel", err)
	}
	shutdown()

	spans := exp.GetSpans()
	pub, ok := findSpan(spans, "queue.publish")
	if !ok {
		t.Fatalf("queue.publish span missing: %+v", spans)
	}
	if pub.SpanKind != trace.SpanKindProducer {
		t.Errorf("publish kind = %v", pub.SpanKind)
	}
	pubTID := pub.SpanContext.TraceID()
	if !strings.HasPrefix(fq.pub.Headers["traceparent"], "00-"+pubTID.String()+"-") {
		t.Errorf("traceparent = %q, want trace id %s", fq.pub.Headers["traceparent"], pubTID)
	}
	consume, ok := findSpan(spans, "queue.consume")
	if !ok {
		t.Fatalf("queue.consume span missing: %+v", spans)
	}
	if consume.SpanKind != trace.SpanKindConsumer {
		t.Errorf("consume kind = %v", consume.SpanKind)
	}
	if consumerTraceID != pubTID.String() || consume.SpanContext.TraceID() != pubTID {
		t.Errorf("consumer trace = %q / %s, want %s", consumerTraceID, consume.SpanContext.TraceID(), pubTID)
	}
	if consume.Parent.TraceID() != pubTID {
		t.Errorf("consume parent trace = %s, want %s", consume.Parent.TraceID(), pubTID)
	}
	if consume.Status.Code != codes.Error {
		t.Errorf("consume status = %v, want Error", consume.Status.Code)
	}
	if v, ok := attrValue(consume.Attributes, "messaging.destination.name"); !ok || v.AsString() != "events" {
		t.Errorf("destination attr = %v, %v", v, ok)
	}
	if consumerReqID != "req-q" {
		t.Errorf("consumer request_id = %q, want req-q", consumerReqID)
	}
	if v, ok := attrValue(consume.Attributes, "request_id"); !ok || v.AsString() != "req-q" {
		t.Errorf("consume request_id attr = %v, %v", v, ok)
	}
}
