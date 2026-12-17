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

var (
	registryMu sync.RWMutex
	registry   []entry
)

// Register adds seeder s under name in registration order. Re-registering an
// existing name replaces that seeder in place (preserving order). Empty names
// or nil seeders panic (programmer error).
func Register(name string, s Seeder) {
	name = strings.TrimSpace(name)
	if name == "" {
		panic("seed: seeder name is empty")
	}
	if s == nil {
		panic("seed: seeder is nil")
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	for i := range registry {
		if registry[i].name == name {
			registry[i].seeder = s
			return
		}
	}
	registry = append(registry, entry{name: name, seeder: s})
}

// Names returns the registered seeder names in registration order.
func Names() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]string, len(registry))
	for i, e := range registry {
		out[i] = e.name
	}
	return out
}

// Run executes registered seeders in registration order. When only is
// non-empty, only the named seeders run (unknown names fail before anything
// runs). Any seeder error aborts execution and is returned wrapped with the
// seeder name.
func Run(ctx context.Context, only ...string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	registryMu.RLock()
	entries := append([]entry(nil), registry...)
	registryMu.RUnlock()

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
