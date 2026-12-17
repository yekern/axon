package tracing

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/yekern/axon/config"
)

// Instance is an independent TracerProvider owned by one Application. It can
// be installed as the compatibility-global provider without disturbing other
// active Application instances; requests/hooks route through the instance
// provider directly.
type Instance struct {
	tp         *sdktrace.TracerProvider
	state      *providerState
	shutdown   func()
	propagator propagation.TextMapPropagator
	enabled    bool
}

// New builds an independent provider without mutating package-global state.
// A disabled config returns a disabled instance whose methods are safe no-ops.
func New(cfg config.TracingConfig) (*Instance, error) {
	if !cfg.Enabled {
		return &Instance{}, nil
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
		return nil, err
	}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", serviceName))),
		sdktrace.WithSampler(sdktrace.TraceIDRatioBased(cfg.SampleRatio)),
		sdktrace.WithBatcher(exporter),
	)
	st := &providerState{tp: tp}
	return &Instance{
		tp:       tp,
		state:    st,
		shutdown: st.bindShutdown(),
		propagator: propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		),
		enabled: true,
	}, nil
}

// Enabled reports whether this instance has a real provider.
func (i *Instance) Enabled() bool { return i != nil && i.enabled && i.tp != nil }

// Provider returns the instance provider (noop when disabled).
func (i *Instance) Provider() trace.TracerProvider {
	if !i.Enabled() {
		return noop.NewTracerProvider()
	}
	return i.tp
}

// Tracer returns a tracer from this instance.
func (i *Instance) Tracer() trace.Tracer {
	return i.Provider().Tracer(instrumentationName)
}

// Propagator returns the W3C propagator used by this instance.
func (i *Instance) Propagator() propagation.TextMapPropagator {
	if i != nil && i.propagator != nil {
		return i.propagator
	}
	return propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
}

// Shutdown flushes and closes this instance provider without clearing a newer
// active provider.
func (i *Instance) Shutdown() {
	if i != nil && i.shutdown != nil {
		i.shutdown()
	}
}

var installedInstances []*Instance // guarded by providerMu

// Install makes inst the compatibility-global provider while keeping other
// active Application instances alive. Disabled instances are a no-op.
func Install(inst *Instance) {
	if !inst.Enabled() {
		return
	}
	providerMu.Lock()
	defer providerMu.Unlock()
	found := false
	for _, existing := range installedInstances {
		if existing == inst {
			found = true
			break
		}
	}
	if !found {
		installedInstances = append(installedInstances, inst)
	}
	activeProvider = inst.tp
	activeState = inst.state
	activeShutdown = inst.shutdown
	activePropagator = inst.propagator
	enabled.Store(true)
	generation++
	otel.SetTracerProvider(inst.tp)
	otel.SetTextMapPropagator(inst.propagator)
}

// RemoveInstance removes inst from the active-instance stack. If it was the
// global provider, the most recent remaining active Application becomes
// current; providers of other Applications are never shut down here.
func RemoveInstance(inst *Instance) {
	if inst == nil || inst.state == nil {
		return
	}
	providerMu.Lock()
	defer providerMu.Unlock()
	for i, existing := range installedInstances {
		if existing == inst {
			installedInstances = append(installedInstances[:i], installedInstances[i+1:]...)
			break
		}
	}
	if activeState != inst.state {
		return
	}
	if len(installedInstances) > 0 {
		next := installedInstances[len(installedInstances)-1]
		if next.Enabled() {
			activeProvider = next.tp
			activeState = next.state
			activeShutdown = next.shutdown
			activePropagator = next.propagator
			enabled.Store(true)
			generation++
			otel.SetTracerProvider(next.tp)
			otel.SetTextMapPropagator(next.propagator)
			return
		}
	}
	activeProvider = nil
	activeState = nil
	activeShutdown = nil
	activePropagator = nil
	enabled.Store(false)
	generation++
	otel.SetTracerProvider(noop.NewTracerProvider())
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
}

type providerCtxKey struct{}

// WithProvider attaches an Application tracer provider to ctx.
func WithProvider(ctx context.Context, tp trace.TracerProvider) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if tp == nil {
		return ctx
	}
	return context.WithValue(ctx, providerCtxKey{}, tp)
}

// ProviderFromContext returns the tracer provider attached to ctx, or nil.
func ProviderFromContext(ctx context.Context) trace.TracerProvider {
	if ctx == nil {
		return nil
	}
	p, _ := ctx.Value(providerCtxKey{}).(trace.TracerProvider)
	return p
}

// TracerFromContext returns the context-bound tracer when present, otherwise
// the process-global tracer compatibility fallback.
func TracerFromContext(ctx context.Context) trace.Tracer {
	if p := ProviderFromContext(ctx); p != nil {
		return p.Tracer(instrumentationName)
	}
	return Tracer()
}
