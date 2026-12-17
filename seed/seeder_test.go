package seed

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type seedFunc struct {
	run func(context.Context) error
}

func (s seedFunc) Run(ctx context.Context) error { return s.run(ctx) }

func resetRegistry() {
	registryMu.Lock()
	registry = nil
	registryMu.Unlock()
}

func TestRegisterAndRun(t *testing.T) {
	resetRegistry()
	t.Cleanup(resetRegistry)
	var order []string
	mk := func(name string) Seeder {
		return seedFunc{run: func(context.Context) error {
			order = append(order, name)
			return nil
		}}
	}
	Register("users", mk("users"))
	Register("posts", mk("posts"))
	Register("comments", mk("comments"))
	if got := Names(); !reflect.DeepEqual(got, []string{"users", "posts", "comments"}) {
		t.Fatalf("Names = %v", got)
	}
	if err := Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !reflect.DeepEqual(order, []string{"users", "posts", "comments"}) {
		t.Fatalf("order = %v", order)
	}

	// --only runs matching seeder(s) in registration order.
	order = nil
	if err := Run(context.Background(), "posts"); err != nil {
		t.Fatalf("Run only: %v", err)
	}
	if !reflect.DeepEqual(order, []string{"posts"}) {
		t.Fatalf("only order = %v", order)
	}
	order = nil
	if err := Run(context.Background(), "comments,users"); err != nil {
		t.Fatalf("Run comma only: %v", err)
	}
	if !reflect.DeepEqual(order, []string{"users", "comments"}) {
		t.Fatalf("comma only order = %v", order)
	}

	// Unknown only fails before running anything.
	order = nil
	if err := Run(context.Background(), "missing"); err == nil || !strings.Contains(err.Error(), "unknown seeder") {
		t.Fatalf("unknown only err = %v", err)
	}
	if len(order) != 0 {
		t.Fatalf("unknown only ran seeders: %v", order)
	}

	// Re-registering replaces in place.
	Register("posts", mk("posts-v2"))
	if got := Names(); !reflect.DeepEqual(got, []string{"users", "posts", "comments"}) {
		t.Fatalf("Names after replace = %v", got)
	}
	order = nil
	if err := Run(context.Background(), "posts"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []string{"posts-v2"}) {
		t.Fatalf("replacement order = %v", order)
	}
}

func TestRunErrorAndInvalid(t *testing.T) {
	resetRegistry()
	t.Cleanup(resetRegistry)
	boom := errors.New("boom")
	Register("first", seedFunc{run: func(context.Context) error { return boom }})
	ranLater := false
	Register("later", seedFunc{run: func(context.Context) error { ranLater = true; return nil }})
	err := Run(context.Background())
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "first") {
		t.Fatalf("Run error = %v", err)
	}
	if ranLater {
		t.Fatal("seeder after failure should not run")
	}

	for _, tc := range []struct {
		name string
		fn   func()
	}{
		{"empty name", func() { Register("", seedFunc{}) }},
		{"nil seeder", func() { Register("x", nil) }},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("%s: expected panic", tc.name)
				}
			}()
			tc.fn()
		}()
	}

	// Empty/whitespace only selector is a no-op.
	ranLater = false
	if err := Run(context.Background(), " "); err != nil {
		t.Fatalf("blank only: %v", err)
	}
	if ranLater {
		t.Fatal("blank only should not run all seeders")
	}
}

func TestRegisterConcurrent(t *testing.T) {
	resetRegistry()
	t.Cleanup(resetRegistry)
	const n = 32
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			Register(fmt.Sprintf("s-%02d", i), seedFunc{run: func(context.Context) error { return nil }})
			_ = Names()
			_ = Run(context.Background())
		}(i)
	}
	wg.Wait()
	if got := len(Names()); got != n {
		t.Fatalf("registered %d seeders, want %d", got, n)
	}
	if err := Run(context.Background()); err != nil {
		t.Fatalf("Run after concurrent register: %v", err)
	}
}
