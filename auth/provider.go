package auth

import (
	"errors"
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/container"
)

// Provider registers the JWT guard registry and a default deny-all authorizer
// (core §2 builtins, rows 8–9). The authorizer is bound in Boot as a fallback
// only, so business providers — whose Register runs before Boot — can override
// it with a DB-backed Authorizer via Instance("authorizer", ...).
func Provider() container.Provider { return &provider{} }

type provider struct{}

func (p *provider) Name() string { return "auth" }

func (p *provider) Register(app container.Application) error {
	return app.Container().Singleton("jwt", func(c *container.Container) (*GuardRegistry, error) {
		cc, err := container.Resolve[cache.CacheInterface](c, "cache")
		if err != nil {
			return nil, err
		}
		return NewGuardRegistry(app.Config().JWT, cc)
	})
}

func (p *provider) Boot(app container.Application) error {
	if _, err := container.Resolve[*GuardRegistry](app.Container(), "jwt"); err != nil {
		return err
	}

	// Default authorizer: only when the app did not bind its own.
	if _, err := container.Resolve[Authorizer](app.Container(), "authorizer"); err != nil {
		if !errors.Is(err, container.ErrNotFound) {
			return err
		}
		cc, err := container.Resolve[cache.CacheInterface](app.Container(), "cache")
		if err != nil {
			return err
		}
		// nil PermissionProvider → Check always denies (fail closed).
		if err := app.Container().Instance("authorizer", NewRBACAuthorizer(cc, nil, 0, 5*time.Minute)); err != nil {
			return err
		}
	}
	return nil
}
