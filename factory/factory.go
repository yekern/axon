// Package factory provides a lightweight generic model factory with named
// states, deterministic seeding (gofakeit) and GORM persistence helpers -
// factory.md.
package factory

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brianvoe/gofakeit/v7"
	"gorm.io/gorm"
)

// Definition describes how to build values of T for one factory name.
type Definition[T any] struct {
	name  string
	build func(f *gofakeit.Faker) T

	mu     sync.RWMutex
	states map[string]func(T) T
}

// Registry is an isolated namespace of factory definitions. Package-level
// Define/Make/Create/Count operate on DefaultRegistry() for backwards
// compatibility; an Application owns a scoped Registry (with fallback lookup
// into the default registry so init()-registered generated factories work).
type Registry struct {
	mu       sync.RWMutex
	defs     map[string]any
	fallback *Registry
}

var defaultRegistry = NewRegistry()

// NewRegistry returns an empty independent registry.
func NewRegistry() *Registry { return &Registry{defs: map[string]any{}} }

// NewScopedRegistry returns a registry with its own definitions and fallback
// lookup into the process-wide default registry.
func NewScopedRegistry() *Registry {
	r := NewRegistry()
	r.fallback = defaultRegistry
	return r
}

// DefaultRegistry returns the process-wide compatibility registry.
func DefaultRegistry() *Registry { return defaultRegistry }

// Names returns the factory names registered directly in r, sorted.
func (r *Registry) Names() []string {
	if r == nil {
		r = defaultRegistry
	}
	r.mu.RLock()
	out := make([]string, 0, len(r.defs))
	for name := range r.defs {
		out = append(out, name)
	}
	r.mu.RUnlock()
	sort.Strings(out)
	return out
}

func (r *Registry) register(name string, def any) {
	if r == nil {
		r = defaultRegistry
	}
	r.mu.Lock()
	r.defs[name] = def
	r.mu.Unlock()
}

func (r *Registry) lookupRaw(name string) (any, bool) {
	if r == nil {
		r = defaultRegistry
	}
	r.mu.RLock()
	raw, ok := r.defs[name]
	r.mu.RUnlock()
	if ok {
		return raw, true
	}
	if r.fallback != nil {
		return r.fallback.lookupRaw(name)
	}
	return nil, false
}

// DefineIn registers a factory definition under name in r (or the default
// registry when r is nil). Invalid names/builders panic (programmer error).
func DefineIn[T any](r *Registry, name string, build func(f *gofakeit.Faker) T) *Definition[T] {
	if name == "" {
		panic("factory: definition name is empty")
	}
	if build == nil {
		panic("factory: definition build func is nil")
	}
	d := &Definition[T]{
		name:   name,
		build:  build,
		states: make(map[string]func(T) T),
	}
	if r == nil {
		r = defaultRegistry
	}
	r.register(name, d)
	return d
}

// Define registers a factory definition in the default registry.
func Define[T any](name string, build func(f *gofakeit.Faker) T) *Definition[T] {
	return DefineIn(defaultRegistry, name, build)
}

// State registers a named variant applied to the built value (e.g. "admin").
func (d *Definition[T]) State(name string, apply func(T) T) *Definition[T] {
	if d == nil {
		panic("factory: nil definition")
	}
	if name == "" {
		panic("factory: state name is empty")
	}
	if apply == nil {
		panic("factory: state apply func is nil")
	}
	d.mu.Lock()
	if d.states == nil {
		d.states = make(map[string]func(T) T)
	}
	d.states[name] = apply
	d.mu.Unlock()
	return d
}

type options struct {
	states    []string
	overrides []func(any) any
	seed      int64
	hasSeed   bool
}

// Option configures Make/Create/Count.
type Option func(*options)

// WithState applies the named Definition.State variant (in call order).
func WithState(name string) Option {
	return func(o *options) { o.states = append(o.states, name) }
}

// WithOverrides applies fn to the built value after states (type-checked by
// Make/Create/Count). Multiple overrides run in call order.
func WithOverrides[T any](fn func(T) T) Option {
	return func(o *options) {
		if fn != nil {
			o.overrides = append(o.overrides, func(v any) any { return fn(v.(T)) })
		}
	}
}

// WithSeed makes the factory deterministic: the same seed produces the same
// value(s) for Make/Create/Count.
func WithSeed(seed int64) Option {
	return func(o *options) {
		o.seed = seed
		o.hasSeed = true
	}
}

func resolveOptions(opts []Option) options {
	var o options
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	return o
}

var (
	unseededBase = uint64(time.Now().UnixNano())
	unseededSeq  atomic.Uint64
)

// newFaker builds a PCG-backed faker so every seed - including zero - is
// deterministic (gofakeit.New(0) instead selects a crypto-random seed).
func newFaker(seed uint64) *gofakeit.Faker {
	return gofakeit.NewFaker(rand.NewPCG(seed, seed), true)
}

func seedFor(o options) uint64 {
	if o.hasSeed {
		return uint64(o.seed)
	}
	return unseededBase + unseededSeq.Add(1)
}

func lookupIn[T any](r *Registry, name string) *Definition[T] {
	raw, ok := r.lookupRaw(name)
	if !ok {
		panic(fmt.Sprintf("factory: no definition for %q", name))
	}
	d, ok := raw.(*Definition[T])
	if !ok {
		panic(fmt.Sprintf("factory: definition %q has type %s, want %s", name, reflect.TypeOf(raw).String(), reflect.TypeFor[T]().String()))
	}
	return d
}

func lookup[T any](name string) *Definition[T] {
	return lookupIn[T](defaultRegistry, name)
}

func (d *Definition[T]) makeWith(f *gofakeit.Faker, o options) T {
	v := d.build(f)
	for _, stateName := range o.states {
		d.mu.RLock()
		apply, ok := d.states[stateName]
		d.mu.RUnlock()
		if !ok {
			panic(fmt.Sprintf("factory: definition %q has no state %q", d.name, stateName))
		}
		v = apply(v)
	}
	for _, override := range o.overrides {
		v = override(v).(T)
	}
	return v
}

// MakeIn builds a value using r (nil uses the default registry).
func MakeIn[T any](r *Registry, name string, opts ...Option) T {
	d := lookupIn[T](r, name)
	o := resolveOptions(opts)
	return d.makeWith(newFaker(seedFor(o)), o)
}

// Make builds a value in memory using the default registry.
func Make[T any](name string, opts ...Option) T {
	return MakeIn[T](defaultRegistry, name, opts...)
}

// CreateIn builds and inserts a value using db with the registry r.
func CreateIn[T any](r *Registry, name string, db *gorm.DB, opts ...Option) T {
	if db == nil {
		panic("factory: Create with nil db")
	}
	v := MakeIn[T](r, name, opts...)
	out, err := createInstance(name, db, v)
	if err != nil {
		panic(fmt.Errorf("factory: create %q: %w", name, err))
	}
	return out
}

// Create builds and inserts a value using the default registry.
func Create[T any](name string, db *gorm.DB, opts ...Option) T {
	return CreateIn[T](defaultRegistry, name, db, opts...)
}

// createInstance persists v, handling both value models and pointer-typed
// definitions.
func createInstance[T any](name string, db *gorm.DB, v T) (T, error) {
	if reflect.TypeFor[T]().Kind() == reflect.Pointer {
		if reflect.ValueOf(v).IsNil() {
			return v, fmt.Errorf("definition %q returned a nil pointer", name)
		}
		if err := db.Create(v).Error; err != nil {
			return v, err
		}
		return v, nil
	}
	if err := db.Create(&v).Error; err != nil {
		return v, err
	}
	return v, nil
}

// CountIn builds n values using r and inserts them into db.
func CountIn[T any](r *Registry, name string, n int, db *gorm.DB, opts ...Option) []T {
	if n <= 0 {
		return []T{}
	}
	if db == nil {
		panic("factory: Count with nil db")
	}
	d := lookupIn[T](r, name)
	o := resolveOptions(opts)
	f := newFaker(seedFor(o))
	out := make([]T, 0, n)
	for i := 0; i < n; i++ {
		v := d.makeWith(f, o)
		persisted, err := createInstance(name, db, v)
		if err != nil {
			panic(fmt.Errorf("factory: count %q item %d: %w", name, i, err))
		}
		out = append(out, persisted)
	}
	return out
}

// Count builds n values using the default registry and inserts them into db.
func Count[T any](name string, n int, db *gorm.DB, opts ...Option) []T {
	return CountIn[T](defaultRegistry, name, n, db, opts...)
}
