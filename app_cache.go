package axon

import "github.com/yekern/axon/cache"

// Cache returns the shared cache, or nil before bootstrap.
func (a *Application) Cache() cache.CacheInterface { return a.cache }

// SetCache stores the assembled cache backend.
func (a *Application) SetCache(c cache.CacheInterface) { a.cache = c }
