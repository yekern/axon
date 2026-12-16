// Package container implements the manual dependency-injection container:
// bindings (Singleton/Transient/Instance/Alias), typed resolution, and
// circular-dependency detection. It is the only assembly mechanism — no
// compile-time code generation (see core-architecture §2).
package container

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// Sentinel errors returned by the container.
var (
	ErrNotFound       = errors.New("container: binding not found")
	ErrAlreadyBound   = errors.New("container: binding name already exists")
	ErrCircular       = errors.New("container: circular dependency detected")
	ErrTypeMismatch   = errors.New("container: resolved value has wrong type")
	ErrInvalidFactory = errors.New("container: invalid factory")
)

var (
	containerType = reflect.TypeOf((*Container)(nil))
	errorType     = reflect.TypeOf((*error)(nil)).Elem()
)

// Definition describes how to construct a single binding.
type Definition struct {
	resolve func(*Container) (any, error)
	shared  bool // true = singleton (built once, cached); false = transient
}

// call is an in-flight singleton build. Concurrent first-use of the same name
// shares one build via the WaitGroup (singleflight) instead of building twice.
type call struct {
	wg  sync.WaitGroup
	val any
	err error
}

// chainSet is the per-goroutine resolution chain used for cycle detection.
type chainSet struct {
	names map[string]bool
}

// Container is a small manual DI container.
//
// A binding's factory may take zero arguments or a single *Container (to
// resolve dependencies), and may return a single value or (value, error).
// Singletons are built lazily on first Resolve; Transients rebuild each time.
// Concurrent resolution of a not-yet-built singleton is singleflight: callers
// share one build and one result. Circular dependencies (A → … → A) are
// detected per resolution chain and reported as ErrCircular.
type Container struct {
	mu        sync.Mutex
	bindings  map[string]Definition
	instances map[string]any
	aliases   map[string]string
	calls     map[string]*call // in-flight singleton builds (singleflight)
	chains    sync.Map         // goroutine id (int64) → *chainSet
}

// New returns an empty Container.
func New() *Container {
	return &Container{
		bindings:  make(map[string]Definition),
		instances: make(map[string]any),
		aliases:   make(map[string]string),
		calls:     make(map[string]*call),
	}
}

// Singleton binds a factory whose result is built once and cached.
func (c *Container) Singleton(name string, factory any) error {
	return c.bind(name, factory, true)
}

// Transient binds a factory whose result is rebuilt on every Resolve.
func (c *Container) Transient(name string, factory any) error {
	return c.bind(name, factory, false)
}

func (c *Container) bind(name string, factory any, shared bool) error {
	if name == "" {
		return fmt.Errorf("%w: empty binding name", ErrInvalidFactory)
	}
	resolve, err := buildResolver(factory)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.checkNameTakenLocked(name); err != nil {
		return err
	}
	c.bindings[name] = Definition{resolve: resolve, shared: shared}
	return nil
}

// Instance binds an already-constructed value as a singleton.
func (c *Container) Instance(name string, v any) error {
	if name == "" {
		return fmt.Errorf("%w: empty binding name", ErrInvalidFactory)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.checkNameTakenLocked(name); err != nil {
		return err
	}
	c.instances[name] = v
	return nil
}

// checkNameTakenLocked rejects a binding/instance name that already exists as a
// binding, instance, or alias — the binding namespace and alias namespace are
// one name space, so neither can shadow the other.
func (c *Container) checkNameTakenLocked(name string) error {
	if _, exists := c.bindings[name]; exists {
		return fmt.Errorf("%w: %q", ErrAlreadyBound, name)
	}
	if _, exists := c.instances[name]; exists {
		return fmt.Errorf("%w: %q", ErrAlreadyBound, name)
	}
	if _, exists := c.aliases[name]; exists {
		return fmt.Errorf("%w: %q is an alias", ErrAlreadyBound, name)
	}
	return nil
}

// Alias registers alias as another resolvable name for target. The target may
// be bound before or after this call. It is a no-op when alias already names a
// binding or instance (an alias must never shadow them). Re-aliasing an
// existing alias overwrites its target, matching the void signature.
func (c *Container) Alias(alias, target string) {
	if alias == "" || target == "" || alias == target {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.bindings[alias]; exists {
		return
	}
	if _, exists := c.instances[alias]; exists {
		return
	}
	c.aliases[alias] = target
}

// Resolve returns the value bound under name as any.
func (c *Container) Resolve(name string) (any, error) {
	return c.resolve(name)
}

func (c *Container) resolve(name string) (any, error) {
	canonical, err := c.canonicalName(name)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if v, exists := c.instances[canonical]; exists {
		c.mu.Unlock()
		return v, nil
	}
	def, ok := c.bindings[canonical]
	c.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrNotFound, name)
	}

	if !def.shared {
		return c.withChain(canonical, func() (any, error) { return def.resolve(c) })
	}

	// Singleton: singleflight so concurrent first-use shares one build.
	return c.withChain(canonical, func() (any, error) {
		c.mu.Lock()
		if cl, inFlight := c.calls[canonical]; inFlight {
			c.mu.Unlock()
			cl.wg.Wait()
			return cl.val, cl.err
		}
		cl := &call{}
		cl.wg.Add(1)
		c.calls[canonical] = cl
		c.mu.Unlock()

		v, err := def.resolve(c)

		c.mu.Lock()
		if err == nil {
			c.instances[canonical] = v
		}
		delete(c.calls, canonical)
		cl.val, cl.err = v, err
		c.mu.Unlock()
		cl.wg.Done()
		return v, err
	})
}

// withChain runs fn while tracking canonical in the current goroutine's
// resolution chain. Re-entering the same name on the same goroutine
// (A → … → A) returns ErrCircular instead of deadlocking or recursing forever.
func (c *Container) withChain(canonical string, fn func() (any, error)) (any, error) {
	id := goid()
	csAny, _ := c.chains.LoadOrStore(id, &chainSet{names: make(map[string]bool)})
	cs := csAny.(*chainSet)
	if cs.names[canonical] {
		return nil, fmt.Errorf("%w: %q", ErrCircular, canonical)
	}
	cs.names[canonical] = true
	defer func() {
		delete(cs.names, canonical)
		if len(cs.names) == 0 {
			c.chains.Delete(id)
		}
	}()
	return fn()
}

// canonicalName follows alias chains to the target binding name, detecting
// alias cycles.
func (c *Container) canonicalName(name string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	current := name
	visited := make(map[string]bool)
	for {
		if visited[current] {
			return "", fmt.Errorf("%w: alias cycle involving %q", ErrCircular, name)
		}
		visited[current] = true
		target, ok := c.aliases[current]
		if !ok {
			return current, nil
		}
		current = target
	}
}

// Resolve returns the value bound under name, asserting its type to T.
func Resolve[T any](c *Container, name string) (T, error) {
	var zero T
	v, err := c.resolve(name)
	if err != nil {
		return zero, err
	}
	tv, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("%w: %q is %T, not %T", ErrTypeMismatch, name, v, zero)
	}
	return tv, nil
}

// buildResolver validates a factory and returns a resolver that invokes it.
//
// Supported factory shapes:
//
//	func() T
//	func() (T, error)
//	func(*Container) T
//	func(*Container) (T, error)
func buildResolver(factory any) (func(*Container) (any, error), error) {
	if factory == nil {
		return nil, fmt.Errorf("%w: nil factory", ErrInvalidFactory)
	}
	fv := reflect.ValueOf(factory)
	ft := fv.Type()
	if ft.Kind() != reflect.Func {
		return nil, fmt.Errorf("%w: %T is not a function", ErrInvalidFactory, factory)
	}
	if fv.IsNil() {
		return nil, fmt.Errorf("%w: nil function", ErrInvalidFactory)
	}

	nin, nout := ft.NumIn(), ft.NumOut()
	if nin > 1 || (nin == 1 && ft.In(0) != containerType) {
		return nil, fmt.Errorf("%w: %T must take zero args or one *Container", ErrInvalidFactory, factory)
	}
	if nout < 1 || nout > 2 {
		return nil, fmt.Errorf("%w: %T must return (T) or (T, error)", ErrInvalidFactory, factory)
	}
	returnsErr := nout == 2
	if returnsErr && ft.Out(1) != errorType {
		return nil, fmt.Errorf("%w: %T second return must be error", ErrInvalidFactory, factory)
	}

	return func(c *Container) (any, error) {
		var args []reflect.Value
		if nin == 1 {
			args = []reflect.Value{reflect.ValueOf(c)}
		}
		out := fv.Call(args)
		if returnsErr {
			if !out[1].IsNil() {
				return nil, out[1].Interface().(error)
			}
		}
		return out[0].Interface(), nil
	}, nil
}

// goid returns the current goroutine ID from runtime.Stack. The format is
// stable ("goroutine N [...]:"), and this is used only to key per-goroutine
// cycle-detection chains. A parse failure falls back to 0, which merely makes
// those goroutines share a chain (never a correctness hazard for boot-time
// construction, which is single-goroutine).
func goid() int64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	s := strings.TrimPrefix(string(buf[:n]), "goroutine ")
	if i := strings.IndexByte(s, ' '); i > 0 {
		if id, err := strconv.ParseInt(s[:i], 10, 64); err == nil {
			return id
		}
	}
	return 0
}
