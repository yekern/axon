package axon

import (
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/container"
)

// Cache returns the shared cache, or nil before the cache provider has booted.
func (a *Application) Cache() cache.CacheInterface {
	c, err := container.Resolve[cache.CacheInterface](a.container, "cache")
	if err != nil {
		return nil
	}
	return c
}
