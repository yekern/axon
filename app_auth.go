package axon

import (
	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/container"
)

// JWT returns the multi-guard JWT registry, or nil before the auth provider
// has booted.
func (a *Application) JWT() *auth.GuardRegistry {
	j, err := container.Resolve[*auth.GuardRegistry](a.container, "jwt")
	if err != nil {
		return nil
	}
	return j
}
