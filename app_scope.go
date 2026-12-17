package axon

import (
	"fmt"
	"time"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/crypt"
	"github.com/yekern/axon/factory"
	"github.com/yekern/axon/seed"
)

// Location returns the Application-scoped timezone. It defaults to time.Local
// until bootstrap applies app.timezone.
func (a *Application) Location() *time.Location {
	if a == nil || a.location == nil {
		return time.Local
	}
	return a.location
}

// SetLocation stores the Application-scoped timezone.
func (a *Application) SetLocation(loc *time.Location) error {
	if loc == nil {
		loc = time.Local
	}
	return a.setCoreDependency("location", func() { a.location = loc })
}

// IDStrategy returns the Application-scoped Model primary-key strategy.
func (a *Application) IDStrategy() string {
	if a == nil || a.idStrategy == "" {
		return "snowflake"
	}
	return a.idStrategy
}

// SetIDStrategy stores the Application-scoped Model ID strategy.
func (a *Application) SetIDStrategy(s string) error {
	if s == "" {
		s = "snowflake"
	}
	return a.setCoreDependency("id_strategy", func() { a.idStrategy = s })
}

// SnowflakeNode returns the Application-scoped snowflake node ID.
func (a *Application) SnowflakeNode() int64 {
	if a == nil {
		return 1
	}
	return a.snowflakeNode
}

// SetSnowflakeNode stores the Application-scoped snowflake node ID.
func (a *Application) SetSnowflakeNode(node int64) error {
	if node < 0 || node > 1023 {
		return fmt.Errorf("axon: invalid app.snowflake_node %d (want 0..1023)", node)
	}
	return a.setCoreDependency("snowflake_node", func() { a.snowflakeNode = node })
}

// PolicyRegistry returns the Application-scoped authorization policy registry.
func (a *Application) PolicyRegistry() *auth.PolicyRegistry {
	if a == nil || a.policies == nil {
		return auth.DefaultPolicyRegistry()
	}
	return a.policies
}

// RegisterPolicy registers a policy in this Application's registry.
func (a *Application) RegisterPolicy(resource string, p auth.Policy) {
	a.PolicyRegistry().Register(resource, p)
}

// Factories returns the Application-scoped model factory registry.
func (a *Application) Factories() *factory.Registry {
	if a == nil || a.factories == nil {
		return factory.DefaultRegistry()
	}
	return a.factories
}

// Seeders returns the Application-scoped seeder registry.
func (a *Application) Seeders() *seed.Registry {
	if a == nil || a.seeders == nil {
		return seed.DefaultRegistry()
	}
	return a.seeders
}

// CryptScope returns the Application-scoped cipher scope (explicit alternative
// to the process-global crypt.Default compatibility shim).
func (a *Application) CryptScope() *crypt.Scope {
	if a == nil {
		return nil
	}
	return a.cryptScope
}
