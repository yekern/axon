// Package factory provides a lightweight generic model factory with named
// states, deterministic seeding (gofakeit) and GORM persistence helpers -
// factory.md.
package factory

import (
	"fmt"
	"math/rand/v2"
	"reflect"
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

var (
	registryMu sync.RWMutex
	registry   = map[string]any{}
)

// Define registers a factory definition under name, replacing any previous
// definition with the same name. The definition is addressable via Make/Create/
// Count with the same type T. Invalid names/builders panic (programmer error).
func Define[T any](name string, build func(f *gofakeit.Faker) T) *Definition[T] {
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
	registryMu.Lock()
	registry[name] = d
	registryMu.Unlock()
	return d
}

// State registers a named variant applied to the built value (e.g. "admin").
// It is chainable; registering the same state name replaces it.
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
	// Atomic sequence mixed with a process-start time avoids same-tick
	// collisions between concurrent unseeded calls.
	return unseededBase + unseededSeq.Add(1)
}

func lookup[T any](name string) *Definition[T] {
	registryMu.RLock()
	raw, ok := registry[name]
	registryMu.RUnlock()
	if !ok {
		panic(fmt.Sprintf("factory: no definition for %q", name))
	}
	d, ok := raw.(*Definition[T])
	if !ok {
		panic(fmt.Sprintf("factory: definition %q has type %s, want %s", name, reflect.TypeOf(raw).String(), reflect.TypeFor[T]().String()))
	}
	return d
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

// Make builds a value in memory without touching a database. Optional
// WithSeed makes the output deterministic; WithState/WithOverrides modify the
// built value.
func Make[T any](name string, opts ...Option) T {
	d := lookup[T](name)
	o := resolveOptions(opts)
	return d.makeWith(newFaker(seedFor(o)), o)
}

// Create builds and inserts a value using db. Persistence errors (and nil db)
// panic because the contract signature returns T (tests should fail loudly).
func Create[T any](name string, db *gorm.DB, opts ...Option) T {
	if db == nil {
		panic("factory: Create with nil db")
	}
	v := Make[T](name, opts...)
	out, err := createInstance(name, db, v)
	if err != nil {
		panic(fmt.Errorf("factory: create %q: %w", name, err))
	}
	return out
}

// createInstance persists v, handling both value models (pass &v so GORM can
// write the generated ID back into the returned copy) and pointer-typed
// definitions (pass the pointer itself rather than **T).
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

// Count builds n values (using one shared faker stream so a WithSeed produces
// a deterministic sequence) and inserts them using db. n <= 0 returns an empty
// slice without touching db.
func Count[T any](name string, n int, db *gorm.DB, opts ...Option) []T {
	if n <= 0 {
		return []T{}
	}
	if db == nil {
		panic("factory: Count with nil db")
	}
	d := lookup[T](name)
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
