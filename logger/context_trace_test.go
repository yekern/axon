package logger

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

func TestWithContextTraceID(t *testing.T) {
	cfg := testFileConfig(t)
	if err := Init(cfg); err != nil {
		t.Fatalf("Init: %v", err)
	}
	tid, err := trace.TraceIDFromHex("0102030405060708090a0b0c0d0e0f10")
	if err != nil {
		t.Fatal(err)
	}
	sid, err := trace.SpanIDFromHex("0102030405060708")
	if err != nil {
		t.Fatal(err)
	}
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    tid,
		SpanID:     sid,
		TraceFlags: trace.FlagsSampled,
	}))
	ctx = WithRequestID(ctx, "req-trace")
	WithContext(ctx).Info("traced")
	Sync()
	got := readLog(t, cfg.File.Path)
	if !strings.Contains(got, `"trace_id":"0102030405060708090a0b0c0d0e0f10"`) {
		t.Fatalf("log missing trace_id: %s", got)
	}
	if !strings.Contains(got, `"request_id":"req-trace"`) {
		t.Fatalf("log missing request_id: %s", got)
	}
}
