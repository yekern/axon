// Package redis builds the shared go-redis client used as the backend for
// cache / queue / cron lock / session / ws-bus. The raw client is not exposed
// to business code; abilities consume it through their own interfaces.
package redis

import (
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// New builds a go-redis client from cfg. It does not connect (lazy); bootstrap
// validates the connection with a Ping before serving.
func New(cfg config.RedisConfig) *goredis.Client {
	return goredis.NewClient(&goredis.Options{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
		PoolSize: cfg.PoolSize,
	})
}
