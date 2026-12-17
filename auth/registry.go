package auth

import (
	"errors"
	"fmt"
	"sort"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

// GuardRegistry holds one JWTManager per named guard (multi-guard): independent
// account systems (admin/api/…) each with their own secret/issuer/audience.
// Routes select a guard via Route.Guard(name); the default guard applies when
// none is named.
type GuardRegistry struct {
	guards map[string]*JWTManager
	def    string
}

// NewGuardRegistry builds a JWTManager for every configured guard and
// validates that the default guard exists.
func NewGuardRegistry(cfg config.JWTConfig, c cache.CacheInterface) (*GuardRegistry, error) {
	def := cfg.Default
	if def == "" {
		def = "default"
	}
	if len(cfg.Guards) == 0 && cfg.Secret != "" {
		// Compatibility shorthand: a top-level jwt.secret configures the
		// configured default guard (defaults to "default").
		cfg.Guards = map[string]config.JWTGuardConfig{def: {Secret: cfg.Secret}}
	}
	if len(cfg.Guards) == 0 {
		return nil, errors.New("auth: at least one jwt guard must be configured")
	}
	if _, ok := cfg.Guards[def]; !ok {
		return nil, fmt.Errorf("auth: default guard %q not configured", def)
	}
	guards := make(map[string]*JWTManager, len(cfg.Guards))
	for name, gc := range cfg.Guards {
		m, err := NewJWTManager(name, gc, c)
		if err != nil {
			return nil, fmt.Errorf("auth: guard %q: %w", name, err)
		}
		guards[name] = m
	}
	return &GuardRegistry{guards: guards, def: def}, nil
}

// Get returns the named guard's manager ("" → default). Unknown names panic:
// bootstrap validates the registry up front, so this is a config error.
func (g *GuardRegistry) Get(name string) *JWTManager {
	if name == "" {
		name = g.def
	}
	m, ok := g.guards[name]
	if !ok {
		panic(fmt.Sprintf("auth: unknown guard %q", name))
	}
	return m
}

// Default returns the default guard's manager.
func (g *GuardRegistry) Default() *JWTManager { return g.Get("") }

// SetCache replaces the cache backend for every guard manager.
func (g *GuardRegistry) SetCache(c cache.CacheInterface) {
	if g == nil {
		return
	}
	for _, m := range g.guards {
		m.SetCache(c)
	}
}

// Names returns all configured guard names, sorted.
func (g *GuardRegistry) Names() []string {
	names := make([]string, 0, len(g.guards))
	for name := range g.guards {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
