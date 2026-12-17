package axon

import "github.com/yekern/axon/cache"

// Cache returns the shared cache, or nil before bootstrap.
func (a *Application) Cache() cache.CacheInterface { return a.cache }

// SetCache stores the assembled cache backend and propagates it to the
// framework components constructed with a cache (JWT refresh/revocation,
// default RBAC permission cache, captcha, sessions, cron locks, notification
// dedup). Call during bootstrap assembly (Providers) before serving; components
// installed by a Provider that hold their own cache are that Provider's
// responsibility.
func (a *Application) SetCache(c cache.CacheInterface) {
	a.cache = c
	if a.jwt != nil {
		a.jwt.SetCache(c)
	}
	if a.authorizer != nil {
		if setter, ok := a.authorizer.(interface{ SetCache(cache.CacheInterface) }); ok {
			setter.SetCache(c)
		}
	}
	if a.captcha != nil {
		if setter, ok := a.captcha.(interface{ SetCache(cache.CacheInterface) }); ok {
			setter.SetCache(c)
		}
	}
	if a.session != nil {
		a.session.SetCache(c)
	}
	if a.cron != nil {
		a.cron.SetCache(c)
	}
	if a.notifier != nil {
		a.notifier.SetDedupStore(c, 0)
	}
}
