package assemble

import (
	"context"
	"fmt"
	"time"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/routerwire"
	bootoptions "github.com/yekern/axon/bootstrap/options"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/cron"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/event"
)

// Minimal constructs only what maintenance commands and their providers need:
// cipher (when configured), database, router and lightweight event/cron
// scaffolds backed by an in-memory cache. It never dials Redis, initializes
// tracing, starts cron, or constructs WebSocket/notification/queue components.
func Minimal(app *axon.Application, cfg *config.Config, opts bootoptions.Options) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cipher, err := resolveCipher(cfg, opts)
	if err != nil {
		return err
	}
	if err := installCipher(app, cipher); err != nil {
		return err
	}
	if cfg.Log.GormLevel != "" {
		for name, conn := range cfg.Database.Connections {
			if conn.LogLevel == "" {
				conn.LogLevel = cfg.Log.GormLevel
				cfg.Database.Connections[name] = conn
			}
		}
	}
	db, err := database.NewManager(cfg.Database, cfg.Log.SlowSQL)
	if err != nil {
		return fmt.Errorf("bootstrap: database: %w", err)
	}
	db.SetScope(database.Scope{
		Env:           cfg.App.Env,
		IDStrategy:    app.IDStrategy(),
		SnowflakeNode: app.SnowflakeNode(),
		Location:      app.Location(),
		Cipher:        app.Cipher(),
	})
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
	if err := routerwire.CreateRouter(app, nil); err != nil {
		return err
	}
	memCfg := config.CacheConfig{Driver: "memory", DefaultTTL: cfg.Cache.DefaultTTL}
	memCache, err := cache.New(memCfg, nil)
	if err != nil {
		return fmt.Errorf("bootstrap: minimal cache: %w", err)
	}
	app.SetCache(memCache)
	app.OnClose(func() { closeCacheBackend(memCache) })

	dispatcher := event.NewDispatcher()
	app.SetEventDispatcher(dispatcher)
	app.OnClose(dispatcher.Close)

	scheduler := cron.NewWithLocation(cfg.Cron, app.Logger(), memCache, app.Location())
	app.SetCron(scheduler)
	app.OnClose(scheduler.Stop)
	return nil
}
