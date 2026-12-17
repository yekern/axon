package axon

import "github.com/yekern/axon/cache"

// Cache returns the shared cache, or nil before bootstrap.
func (a *Application) Cache() cache.CacheInterface { return a.cache }

// SetCache stores the assembled cache backend and propagates it to the
// framework components constructed with a cache (JWT refresh/revocation,
// default RBAC permission cache, captcha, sessions, cron locks, notification
// dedup). Allowed during bootstrap Providers; rejected after Seal. Notification
// dedup is only filled with the default cache when the Provider did not call
// Notifier.SetDedupStore explicitly; components installed by a Provider that
// hold their own cache are that Provider's responsibility.
func (a *Application) SetCache(c cache.CacheInterface) error {
	return a.setCoreDependency("cache", func() {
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
			a.notifier.SetDefaultDedupStore(c, 0)
		}
	})
}
