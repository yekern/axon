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

type providerState struct {
	tp     *sdktrace.TracerProvider
	once   sync.Once
	closed atomic.Bool
}

var (
	enabled          atomic.Bool
	providerMu       sync.Mutex
	activeProvider   *sdktrace.TracerProvider
	activeState      *providerState
	activeShutdown   func()
	activePropagator propagation.TextMapPropagator
	generation       uint64
)

// State is an opaque snapshot of the tracing globals used by bootstrap to
// roll back a failed startup without clobbering a newer provider.
type State struct {
	provider   *sdktrace.TracerProvider
	state      *providerState
	shutdown   func()
	propagator propagation.TextMapPropagator
	enabled    bool
	generation uint64
}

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
// When cfg.Enabled is false it leaves any existing provider untouched and
// returns a no-op shutdown; instrumentation hooks also check Enabled and stay
// zero-overhead when tracing was never enabled.
func Init(cfg config.TracingConfig) (func(), error) {
	if !cfg.Enabled {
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
	st := &providerState{tp: tp}
	shutdown := st.bindShutdown()
	prop := propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)

	providerMu.Lock()
	// Preserve the previous provider (do not shut it down eagerly) so a failed
	// bootstrap can Restore it; successful callers Release the snapshot and
	// stale shutdown callbacks are owner-checked.
	activeProvider = tp
	activeState = st
	activeShutdown = shutdown
	activePropagator = prop
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(prop)
	enabled.Store(true)
	generation++
	providerMu.Unlock()
	return shutdown, nil
}

func (p *providerState) bindShutdown() func() {
	return func() {
		p.once.Do(func() {
			providerMu.Lock()
			owner := activeState == p
			if owner {
				activeProvider = nil
				activeState = nil
				activeShutdown = nil
				activePropagator = nil
				enabled.Store(false)
				generation++
			}
			providerMu.Unlock()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = p.tp.Shutdown(ctx)
			p.closed.Store(true)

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

// Snapshot captures the tracing globals for owner-checked rollback.
func Snapshot() State {
	providerMu.Lock()
	defer providerMu.Unlock()
	return State{
		provider:   activeProvider,
		state:      activeState,
		shutdown:   activeShutdown,
		propagator: activePropagator,
		enabled:    enabled.Load(),
		generation: generation,
	}
}

// Release drops a snapshot without restoring it. A retired provider captured
// in the snapshot is shut down (if it is no longer the active provider).
func Release(s State) {
	if s.state == nil {
		return
	}
	providerMu.Lock()
	current := activeState
	ownedByInstance := false
	for _, inst := range installedInstances {
		if inst != nil && inst.state == s.state {
			ownedByInstance = true
			break
		}
	}
	providerMu.Unlock()
	if current != s.state && !ownedByInstance && s.shutdown != nil {
		s.shutdown()
	}
}

// Restore restores a snapshot captured before an Init. It refuses to resurrect
// a provider that was already shut down and refuses to clobber a newer provider
// installed after this snapshot's immediate successor.
func Restore(s State) {
	providerMu.Lock()
	if s.state != nil && s.state.closed.Load() {
		providerMu.Unlock()
		return
	}
	if activeState == s.state && activeProvider == s.provider {
		providerMu.Unlock()
		return
	}
	// Ownership/generation check: allow rolling back the provider installed
	// immediately after this snapshot (generation == s.generation+1), or
	// restoring when no provider is active; never clobber a newer provider.
	if activeProvider != nil && activeState != s.state && generation > s.generation+1 {
		providerMu.Unlock()
		return
	}
	curShutdown := activeShutdown
	activeProvider = s.provider
	activeState = s.state
	activeShutdown = s.shutdown
	activePropagator = s.propagator
	enabled.Store(s.enabled)
	generation++
	if s.provider != nil {
		otel.SetTracerProvider(s.provider)
	} else {
		otel.SetTracerProvider(noop.NewTracerProvider())
	}
	if s.propagator != nil {
		otel.SetTextMapPropagator(s.propagator)
	} else {
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	}
	providerMu.Unlock()
	if curShutdown != nil {
		curShutdown()
	}
}
