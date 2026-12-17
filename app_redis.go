package axon

import goredis "github.com/redis/go-redis/v9"

// Redis returns the shared go-redis client, or nil before bootstrap.
func (a *Application) Redis() *goredis.Client { return a.redis }

// SetRedis stores the assembled redis client. Provider-phase overrides are
// allowed, but already-constructed cache/queue/rate-limit/bus instances keep
// their original client; runtime replacement after Seal is rejected.
func (a *Application) SetRedis(c *goredis.Client) error {
	return a.setCoreDependency("redis", func() { a.redis = c })
}
