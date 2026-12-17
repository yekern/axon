package axon

import "github.com/yekern/axon/auth"

// JWT returns the multi-guard JWT registry, or nil before bootstrap.
func (a *Application) JWT() *auth.GuardRegistry { return a.jwt }

// SetJWT stores the assembled JWT registry.
func (a *Application) SetJWT(j *auth.GuardRegistry) error {
	return a.setCoreDependency("jwt", func() { a.jwt = j })
}

// Authorizer returns the permission checker, or nil before bootstrap.
func (a *Application) Authorizer() auth.Authorizer { return a.authorizer }

// SetAuthorizer overrides the authorizer (business providers may install a
// DB-backed one after the default is constructed).
func (a *Application) SetAuthorizer(z auth.Authorizer) error {
	return a.setCoreDependency("authorizer", func() { a.authorizer = z })
}
