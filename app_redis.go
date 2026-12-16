package axon

import (
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/container"
)

// Redis returns the shared go-redis client, or nil before the redis provider
// has booted.
func (a *Application) Redis() *goredis.Client {
	c, err := container.Resolve[*goredis.Client](a.container, "redis")
	if err != nil {
		return nil
	}
	return c
}
