// Package seed provides the Seeder interface, an ordered registration
// registry and execution helper for database seeders - factory.md §4.
package seed

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// Seeder populates data. Run returns an error to abort subsequent seeders.
type Seeder interface {
	Run(ctx context.Context) error
}

type entry struct {
	name   string
	seeder Seeder
}

// Registry is an isolated ordered seeder namespace. Package-level Register/
// Names/Run operate on DefaultRegistry() for compatibility; an Application
// owns a scoped Registry with fallback lookup into the default registry so
// init()-registered generated seeders still run.
type Registry struct {
	mu       sync.RWMutex
	entries  []entry
	fallback *Registry
}

var defaultRegistry = NewRegistry()

// NewRegistry returns an empty independent seeder registry.
func NewRegistry() *Registry { return &Registry{} }

// NewScopedRegistry returns a registry with its own entries and fallback lookup
// into the process-wide default registry.
func NewScopedRegistry() *Registry {
	r := NewRegistry()
	r.fallback = defaultRegistry
	return r
}

// DefaultRegistry returns the process-wide compatibility registry.
func DefaultRegistry() *Registry { return defaultRegistry }

// Register adds seeder s under name in r in registration order.
func (r *Registry) Register(name string, s Seeder) {
	if r == nil {
		r = defaultRegistry
	}
	name = strings.TrimSpace(name)
	if name == "" {
		panic("seed: seeder name is empty")
	}
	if s == nil {
		panic("seed: seeder is nil")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.entries {
		if r.entries[i].name == name {
			r.entries[i].seeder = s
			return
		}
	}
	r.entries = append(r.entries, entry{name: name, seeder: s})
}

func (r *Registry) mergedEntries() []entry {
	if r == nil {
		r = defaultRegistry
	}
	r.mu.RLock()
	own := append([]entry(nil), r.entries...)
	fallback := r.fallback
	r.mu.RUnlock()
	if fallback == nil {
		return own
	}
	base := fallback.mergedEntries()
	for _, oe := range own {
		replaced := false
		for i := range base {
			if base[i].name == oe.name {
				base[i].seeder = oe.seeder
				replaced = true
				break
			}
		}
		if !replaced {
			base = append(base, oe)
		}
	}
	return base
}

// Names returns the effective registered seeder names in registration order.
func (r *Registry) Names() []string {
	entries := r.mergedEntries()
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.name
	}
	return out
}

// Run executes registered seeders in order. When only is non-empty, only the
// named seeders run and unknown names fail before anything runs.
func (r *Registry) Run(ctx context.Context, only ...string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	entries := r.mergedEntries()

	selected := entries
	var wanted map[string]bool
	if len(only) > 0 {
		wanted = make(map[string]bool, len(only))
		for _, raw := range only {
			for _, part := range strings.Split(raw, ",") {
				name := strings.TrimSpace(part)
				if name == "" {
					continue
				}
				wanted[name] = true
			}
		}
		if len(wanted) == 0 {
			return nil
		}
		known := make(map[string]bool, len(entries))
		for _, e := range entries {
			known[e.name] = true
		}
		for name := range wanted {
			if !known[name] {
				return fmt.Errorf("seed: unknown seeder %q", name)
			}
		}
		selected = make([]entry, 0, len(wanted))
		for _, e := range entries {
			if wanted[e.name] {
				selected = append(selected, e)
			}
		}
	}

	for _, e := range selected {
		if err := e.seeder.Run(ctx); err != nil {
			return fmt.Errorf("seed: %s: %w", e.name, err)
		}
	}
	return nil
}

// Register is the compatibility wrapper over DefaultRegistry.
func Register(name string, s Seeder) { defaultRegistry.Register(name, s) }

// Names returns the default registry's seeder names.
func Names() []string { return defaultRegistry.Names() }

// Run executes seeders from the default registry.
func Run(ctx context.Context, only ...string) error { return defaultRegistry.Run(ctx, only...) }
