package container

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
// root package. It grows additively as later abilities need more of the root
// (e.g. Config()).
type Application interface {
	Container() *Container
}
