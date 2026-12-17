// Package tracing wires OpenTelemetry into the framework: Init builds the
// global TracerProvider and OTLP exporter, and opt-in hooks instrument gorm,
// http.Client and queue without those capability packages importing tracing -
// tracing.md.
package tracing

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/yekern/axon/config"
)

const instrumentationName = "github.com/yekern/axon/tracing"

var (
	enabled        atomic.Bool
	providerMu     sync.Mutex
	activeProvider *sdktrace.TracerProvider
	activeShutdown func()
)

// newSpanExporter builds the OTLP gRPC exporter; tests replace it with an
// in-memory exporter to exercise Init without a collector.
var newSpanExporter = func(ctx context.Context, endpoint string, insecure bool) (sdktrace.SpanExporter, error) {
	opts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(endpoint)}
	if insecure {
		opts = append(opts, otlptracegrpc.WithInsecure())
	}
	return otlptracegrpc.New(ctx, opts...)
}

// Enabled reports whether tracing instrumentation is active.
func Enabled() bool { return enabled.Load() }

// Tracer returns the framework tracer (a no-op tracer when disabled).
func Tracer() trace.Tracer { return otel.Tracer(instrumentationName) }

// Propagator returns the configured W3C text-map propagator
// (tracecontext + baggage), falling back to a composite propagator.
func Propagator() propagation.TextMapPropagator {
	p := otel.GetTextMapPropagator()
	if p == nil {
		return propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
	}
	return p
}

// Init configures the global OTel TracerProvider with an OTLP gRPC exporter.
// When cfg.Enabled is false it installs a no-op provider and returns a no-op
// shutdown; instrumentation hooks also check Enabled and stay zero-overhead.
func Init(cfg config.TracingConfig) (func(), error) {
	if !cfg.Enabled {
		disableTracing()
		return func() {}, nil
	}
	if err := validateSampleRatio(cfg.SampleRatio); err != nil {
		return nil, err
	}
	serviceName := strings.TrimSpace(cfg.ServiceName)
	if serviceName == "" {
		serviceName = "axon"
	}
	endpoint, insecure := parseEndpoint(cfg.Endpoint)
	exporter, err := newSpanExporter(context.Background(), endpoint, insecure)
	if err != nil {
		return nil, fmt.Errorf("tracing: otlp exporter: %w", err)
	}
	shutdown, err := setupProvider(cfg, serviceName, sdktrace.WithBatcher(exporter))
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = exporter.Shutdown(ctx)
		return nil, err
	}
	return shutdown, nil
}

func validateSampleRatio(ratio float64) error {
	if math.IsNaN(ratio) || ratio < 0 || ratio > 1 {
		return fmt.Errorf("tracing: sample_ratio must be in [0,1], got %v", ratio)
	}
	return nil
}

// parseEndpoint strips an optional http(s) scheme and reports whether the
// gRPC transport should be insecure (plaintext for unqualified/http endpoints).
func parseEndpoint(raw string) (string, bool) {
	ep := strings.TrimSpace(raw)
	if ep == "" {
		ep = "localhost:4317"
	}
	switch {
	case strings.HasPrefix(ep, "http://"):
		return strings.TrimPrefix(ep, "http://"), true
	case strings.HasPrefix(ep, "https://"):
		return strings.TrimPrefix(ep, "https://"), false
	default:
		return ep, true
	}
}

// setupProvider builds the TracerProvider and installs it globally. The extra
// options allow tests to attach an in-memory syncer instead of OTLP.
func setupProvider(cfg config.TracingConfig, serviceName string, opts ...sdktrace.TracerProviderOption) (func(), error) {
	if err := validateSampleRatio(cfg.SampleRatio); err != nil {
		return nil, err
	}
	if serviceName == "" {
		serviceName = "axon"
	}
	providerOpts := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", serviceName))),
		sdktrace.WithSampler(sdktrace.TraceIDRatioBased(cfg.SampleRatio)),
	}
	providerOpts = append(providerOpts, opts...)
	tp := sdktrace.NewTracerProvider(providerOpts...)
	shutdown := makeShutdown(tp)

	providerMu.Lock()
	prev := activeShutdown
	activeProvider = tp
	activeShutdown = shutdown
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	enabled.Store(true)
	providerMu.Unlock()

	// Shut down an overlapping previous provider after installing the new one;
	// its shutdown sees it is no longer the owner and leaves globals untouched.
	if prev != nil {
		prev()
	}
	return shutdown, nil
}

func makeShutdown(tp *sdktrace.TracerProvider) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			providerMu.Lock()
			owner := activeProvider == tp
			if owner {
				activeProvider = nil
				activeShutdown = nil
			}
			providerMu.Unlock()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = tp.Shutdown(ctx)

			providerMu.Lock()
			// Only clear globals if no newer provider was installed while this
			// shutdown was flushing (concurrent Init must win).
			if owner && activeProvider == nil {
				enabled.Store(false)
				otel.SetTracerProvider(noop.NewTracerProvider())
				otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
			}
			providerMu.Unlock()
		})
	}
}

func disableTracing() {
	providerMu.Lock()
	prev := activeShutdown
	activeProvider = nil
	activeShutdown = nil
	enabled.Store(false)
	otel.SetTracerProvider(noop.NewTracerProvider())
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	providerMu.Unlock()
	if prev != nil {
		prev()
	}
}
