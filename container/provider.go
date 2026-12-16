package container

import (
	"github.com/yekern/axon/config"
)

// Provider is a two-phase component.
//
// Register binds factories and singletons into the container (no resolution);
// Boot runs after every provider has registered and resolves dependencies to
// assemble and preheat them (core-architecture §2).
type Provider interface {
	Name() string
	Register(app Application) error
	Boot(app Application) error
}

// Application is the minimal composition-root surface a Provider needs during
// Register/Boot. *axon.Application satisfies it. It is declared here — not as
// the concrete root type — to keep container free of an import cycle with the
// root package.
//
// It deliberately exposes only Container and Config: adding accessors for
// ability types (router, auth, …) would make container depend on packages that
// themselves import container to implement Provider, which becomes an import
// cycle the moment router gains ability packages (core §4.2). Providers that
// need a shared singleton (e.g. the router) resolve it from the container
// instead — bootstrap binds it under a well-known name before Boot.
type Application interface {
	Container() *Container
	Config() *config.Config
}
