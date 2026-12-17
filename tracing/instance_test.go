package tracing

import (
	"context"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/yekern/axon/config"
)

func TestInstanceProviderContextAndOwnership(t *testing.T) {
	expA := tracetest.NewInMemoryExporter()
	expB := tracetest.NewInMemoryExporter()
	prevFactory := newSpanExporter
	newSpanExporter = func(_ context.Context, endpoint string, _ bool) (sdktrace.SpanExporter, error) {
		if endpoint == "collector-a" {
			return keepExporter{expA}, nil
		}
		return keepExporter{expB}, nil
	}
	t.Cleanup(func() { newSpanExporter = prevFactory })
	prev := Snapshot()
	t.Cleanup(func() { Restore(prev) })

	instA, err := New(config.TracingConfig{Enabled: true, Endpoint: "collector-a", ServiceName: "svc-a", SampleRatio: 1})
	if err != nil {
		t.Fatal(err)
	}
	instB, err := New(config.TracingConfig{Enabled: true, Endpoint: "collector-b", ServiceName: "svc-b", SampleRatio: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !instA.Enabled() || !instB.Enabled() {
		t.Fatal("enabled tracing instances report disabled")
	}
	Install(instA)
	Install(instB)
	if !Enabled() {
		t.Fatal("compatibility global should be enabled after Install")
	}

	ctxA := WithProvider(context.Background(), instA.Provider())
	ctxB := WithProvider(context.Background(), instB.Provider())
	_, spA := TracerFromContext(ctxA).Start(ctxA, "ctx-a")
	spA.End()
	_, spB := TracerFromContext(ctxB).Start(ctxB, "ctx-b")
	spB.End()
	_, globalB := Tracer().Start(context.Background(), "global-b")
	globalB.End()

	// Removing the newest instance falls back to the still-active older
	// Application provider; closing B doesn't stop A.
	RemoveInstance(instB)
	_, globalA := Tracer().Start(context.Background(), "global-a-after-b-close")
	globalA.End()
	RemoveInstance(instA)
	if prev.state == nil && Enabled() {
		t.Fatal("removing last Application instance left tracing enabled")
	}
	instB.Shutdown()
	instA.Shutdown()

	spansA := expA.GetSpans()
	spansB := expB.GetSpans()
	if _, ok := findSpan(spansA, "ctx-a"); !ok {
		t.Fatalf("collector A missing ctx-a: %+v", spansA)
	}
	if _, ok := findSpan(spansA, "global-a-after-b-close"); !ok {
		t.Fatalf("collector A missing post-close global span: %+v", spansA)
	}
	if _, ok := findSpan(spansB, "ctx-b"); !ok {
		t.Fatalf("collector B missing ctx-b: %+v", spansB)
	}
	if _, ok := findSpan(spansB, "global-b"); !ok {
		t.Fatalf("collector B missing global-b: %+v", spansB)
	}
	if _, ok := findSpan(spansA, "ctx-b"); ok {
		t.Fatalf("collector A received B context span: %+v", spansA)
	}
	if _, ok := findSpan(spansB, "ctx-a"); ok {
		t.Fatalf("collector B received A context span: %+v", spansB)
	}
}
