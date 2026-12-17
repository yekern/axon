package assemble

import (
	"context"
	"fmt"

	"go.uber.org/zap"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/redis"
)

func (a *Assembler) setupDatabaseRedisCache(ctx context.Context) error {
	cfg := a.cfg
	opts := a.opts
	app := a.app

	// log.gorm_level is the default for connections that do not set their own.
	if cfg.Log.GormLevel != "" {
		for name, conn := range cfg.Database.Connections {
			if conn.LogLevel == "" {
				conn.LogLevel = cfg.Log.GormLevel
				cfg.Database.Connections[name] = conn
			}
		}
	}
	db := opts.Database
	if db == nil {
		var err error
		db, err = database.NewManager(cfg.Database, cfg.Log.SlowSQL)
		if err != nil {
			return fmt.Errorf("bootstrap: database: %w", err)
		}
	}
	db.SetScope(database.Scope{
		Env:           cfg.App.Env,
		IDStrategy:    app.IDStrategy(),
		SnowflakeNode: app.SnowflakeNode(),
		Location:      app.Location(),
		Cipher:        app.Cipher(),
	})
	// Store the manager before Validate so a validation failure still closes
	// any pools it opened. The second hook closes a provider override; the
	// captured instance is always closed even if the getter was never set.
	app.SetDatabase(db)
	app.OnClose(func() {
		if m := app.Database(); m != nil && m != db {
			_ = m.Close()
		}
	})
	app.OnClose(func() { _ = db.Close() })
	if err := db.Validate(ctx); err != nil {
		return err
	}

	rc := opts.Redis
	if rc == nil && cfg.Redis.IsEnabled() {
		rc = redis.New(cfg.Redis)
	}
	if rc != nil {
		// Store the client before Ping so a ping failure still closes its pools.
		app.SetRedis(rc)
		app.OnClose(func() {
			if c := app.Redis(); c != nil && c != rc {
				_ = c.Close()
			}
		})
		app.OnClose(func() { _ = rc.Close() })
		if err := rc.Ping(ctx).Err(); err != nil {
			return fmt.Errorf("bootstrap: redis: %w", err)
		}
	}

	// Only construct the default cache when no override is supplied, so an
	// override does not open (and then leak) a discarded backend.
	var c cache.CacheInterface
	if opts.Cache != nil {
		c = opts.Cache
	} else {
		var err error
		c, err = cache.NewWithDeps(cfg.Cache, cache.Deps{Redis: rc, DB: app.DB(), Env: cfg.App.Env}, opts.CacheDrivers...)
		if err != nil {
			return fmt.Errorf("bootstrap: cache: %w", err)
		}
	}
	app.SetCache(c)
	app.OnClose(func() {
		if cur := app.Cache(); cur != nil && !sameInstance(cur, c) {
			closeCacheBackend(cur)
		}
	})
	app.OnClose(func() { closeCacheBackend(c) })
	if cfg.App.Env == "production" {
		if _, ok := c.(cache.DistributedLockStore); !ok {
			app.Logger().Warn("cache backend is process-local; session/captcha/permissions/rate-limit are not shared across instances",
				zap.String("cache.driver", cfg.Cache.Driver))
		}
	}
	return nil
}
