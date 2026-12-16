package container_test

import (
	"errors"
	"testing"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
	"github.com/yekern/axon/router"
)

func TestSingleton(t *testing.T) {
	c := container.New()
	calls := 0
	if err := c.Singleton("greeting", func() string {
		calls++
		return "hello"
	}); err != nil {
		t.Fatalf("Singleton: %v", err)
	}

	a, err := container.Resolve[string](c, "greeting")
	if err != nil || a != "hello" {
		t.Fatalf("first resolve = %q, %v; want hello", a, err)
	}
	b, err := container.Resolve[string](c, "greeting")
	if err != nil || b != "hello" {
		t.Fatalf("second resolve = %q, %v; want hello", b, err)
	}
	if calls != 1 {
		t.Fatalf("factory called %d times, want 1", calls)
	}
}

func TestTransient(t *testing.T) {
	c := container.New()
	calls := 0
	if err := c.Transient("seq", func() int {
		calls++
		return calls
	}); err != nil {
		t.Fatalf("Transient: %v", err)
	}

	a, err := container.Resolve[int](c, "seq")
	if err != nil || a != 1 {
		t.Fatalf("first resolve = %d, %v; want 1", a, err)
	}
	b, err := container.Resolve[int](c, "seq")
	if err != nil || b != 2 {
		t.Fatalf("second resolve = %d, %v; want 2", b, err)
	}
	if calls != 2 {
		t.Fatalf("factory called %d times, want 2", calls)
	}
}

func TestInstance(t *testing.T) {
	c := container.New()
	type cfg struct{ Name string }
	v := &cfg{Name: "demo"}
	if err := c.Instance("cfg", v); err != nil {
		t.Fatalf("Instance: %v", err)
	}

	got, err := container.Resolve[*cfg](c, "cfg")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != v {
		t.Fatalf("resolved pointer %p != bound %p", got, v)
	}
}

func TestAlias(t *testing.T) {
	c := container.New()
	if err := c.Singleton("database", func() string { return "db-value" }); err != nil {
		t.Fatalf("Singleton: %v", err)
	}
	c.Alias("db", "database")

	got, err := container.Resolve[string](c, "db")
	if err != nil || got != "db-value" {
		t.Fatalf("alias resolve = %q, %v; want db-value", got, err)
	}
	direct, err := container.Resolve[string](c, "database")
	if err != nil || direct != "db-value" {
		t.Fatalf("target resolve = %q, %v; want db-value", direct, err)
	}
}

func TestResolve(t *testing.T) {
	c := container.New()
	if err := c.Instance("s", "text"); err != nil {
		t.Fatalf("Instance: %v", err)
	}

	// type mismatch
	if _, err := container.Resolve[int](c, "s"); !errors.Is(err, container.ErrTypeMismatch) {
		t.Fatalf("type mismatch err = %v, want ErrTypeMismatch", err)
	}
	// not found
	if _, err := container.Resolve[string](c, "missing"); !errors.Is(err, container.ErrNotFound) {
		t.Fatalf("missing err = %v, want ErrNotFound", err)
	}
	// factory error propagates
	if err := c.Singleton("boom", func() (string, error) { return "", errors.New("factory failed") }); err != nil {
		t.Fatalf("Singleton: %v", err)
	}
	if _, err := container.Resolve[string](c, "boom"); err == nil || err.Error() != "factory failed" {
		t.Fatalf("factory err = %v, want factory failed", err)
	}
	// duplicate binding
	if err := c.Instance("s", "again"); !errors.Is(err, container.ErrAlreadyBound) {
		t.Fatalf("duplicate err = %v, want ErrAlreadyBound", err)
	}
	// invalid factory
	if err := c.Singleton("bad", "not-a-func"); !errors.Is(err, container.ErrInvalidFactory) {
		t.Fatalf("invalid factory err = %v, want ErrInvalidFactory", err)
	}
}

func TestCircular(t *testing.T) {
	c := container.New()
	type A struct{ B any }
	type B struct{ A any }

	if err := c.Singleton("a", func(c *container.Container) (*A, error) {
		b, err := container.Resolve[*B](c, "b")
		if err != nil {
			return nil, err
		}
		return &A{B: b}, nil
	}); err != nil {
		t.Fatalf("Singleton a: %v", err)
	}
	if err := c.Singleton("b", func(c *container.Container) (*B, error) {
		a, err := container.Resolve[*A](c, "a")
		if err != nil {
			return nil, err
		}
		return &B{A: a}, nil
	}); err != nil {
		t.Fatalf("Singleton b: %v", err)
	}

	if _, err := container.Resolve[*A](c, "a"); !errors.Is(err, container.ErrCircular) {
		t.Fatalf("circular err = %v, want ErrCircular", err)
	}
}

type testApp struct{ c *container.Container }
func (a *testApp) Container() *container.Container { return a.c }
func (a *testApp) Config() *config.Config          { return nil }
func (a *testApp) Router() *router.Router          { return nil }

type recorder struct {
	name               string
	registered, booted bool
}

func (r *recorder) Name() string { return r.name }

func (r *recorder) Register(app container.Application) error {
	r.registered = true
	return app.Container().Singleton(r.name, func() string { return r.name + "-ok" })
}

func (r *recorder) Boot(app container.Application) error {
	r.booted = true
	_, err := container.Resolve[string](app.Container(), r.name)
	return err
}

func TestProvider(t *testing.T) {
	app := &testApp{c: container.New()}
	p1 := &recorder{name: "p1"}
	p2 := &recorder{name: "p2"}
	providers := []container.Provider{p1, p2}

	// two-phase: all Register, then all Boot
	for _, p := range providers {
		if err := p.Register(app); err != nil {
			t.Fatalf("Register %s: %v", p.Name(), err)
		}
	}
	for _, p := range providers {
		if p == p2 && !p1.registered {
			t.Fatal("expected p1 registered before p2 boots")
		}
		if err := p.Boot(app); err != nil {
			t.Fatalf("Boot %s: %v", p.Name(), err)
		}
	}

	if !p1.registered || !p1.booted || !p2.registered || !p2.booted {
		t.Fatal("provider two-phase flags not all set")
	}
	got, err := container.Resolve[string](app.Container(), "p1")
	if err != nil || got != "p1-ok" {
		t.Fatalf("p1 binding = %q, %v; want p1-ok", got, err)
	}
}
