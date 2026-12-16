package auth

import (
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/container"
)

// Provider registers the JWT guard registry and the default authorizer
// (deny-all until the app overrides "authorizer" with a real PermissionProvider)
// into the container (core §2 builtins, rows 8–9).
func Provider() container.Provider { return &provider{} }

type provider struct{}

func (p *provider) Name() string { return "auth" }

func (p *provider) Register(app container.Application) error {
	app.Container().Singleton("jwt", func(c *container.Container) (*GuardRegistry, error) {
		cc, err := container.Resolve[cache.CacheInterface](c, "cache")
		if err != nil {
			return nil, err
		}
		return NewGuardRegistry(app.Config().JWT, cc)
	})
	app.Container().Singleton("authorizer", func(c *container.Container) (Authorizer, error) {
		cc, err := container.Resolve[cache.CacheInterface](c, "cache")
		if err != nil {
			return nil, err
		}
		// nil PermissionProvider → Check always denies (fail closed); the app
		// overrides this with its own DB-backed authorizer via Instance().
		return NewRBACAuthorizer(cc, nil, 0, 5*time.Minute), nil
	})
	return nil
}

func (p *provider) Boot(app container.Application) error {
	if _, err := container.Resolve[*GuardRegistry](app.Container(), "jwt"); err != nil {
		return err
	}
	_, err := container.Resolve[Authorizer](app.Container(), "authorizer")
	return err
}
