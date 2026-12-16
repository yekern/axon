package axon

import goredis "github.com/redis/go-redis/v9"

// Redis returns the shared go-redis client, or nil before bootstrap.
func (a *Application) Redis() *goredis.Client { return a.redis }

// SetRedis stores the assembled redis client.
func (a *Application) SetRedis(c *goredis.Client) { a.redis = c }
