// Package redis builds the shared go-redis client used as the backend for
// cache / queue / cron lock / session / ws-bus. The raw client is not exposed
// to business code; abilities consume it through their own interfaces.
package redis

import (
	"context"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
)

// New builds a go-redis client from cfg. It does not connect (lazy); the
// connection is validated at Boot via Ping.
func New(cfg config.RedisConfig) *goredis.Client {
	return goredis.NewClient(&goredis.Options{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
		PoolSize: cfg.PoolSize,
	})
}

// Provider binds the redis client singleton and preheats it (Ping) at Boot.
func Provider() container.Provider { return &provider{} }

type provider struct{}

func (p *provider) Name() string { return "redis" }

func (p *provider) Register(app container.Application) error {
	cfg := app.Config()
	app.Container().Singleton("redis", func() *goredis.Client {
		return New(cfg.Redis)
	})
	return nil
}

func (p *provider) Boot(app container.Application) error {
	client, err := container.Resolve[*goredis.Client](app.Container(), "redis")
	if err != nil {
		return err
	}
	return client.Ping(context.Background()).Err()
}
