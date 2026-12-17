package bootflow

import (
	"context"
	"errors"
	"time"

	"github.com/yekern/axon"
	"github.com/yekern/axon/queue"
)

// registerProbes wires the DB/Redis/cron/queue readiness probes. Close hooks
// are registered inside assemble, one per resource as it is created.
func registerProbes(app *axon.Application) {
	// Bound built-in readiness probes so /readyz cannot hang behind a stalled
	// dependency; custom probes registered through RegisterProbe own their
	// timeout policy.
	const probeTimeout = 2 * time.Second
	probeCtx := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), probeTimeout)
	}
	app.RegisterProbe("database", func() error {
		db := app.DB()
		if db == nil {
			return errors.New("database unavailable")
		}
		sqlDB, err := db.DB()
		if err != nil {
			return err
		}
		ctx, cancel := probeCtx()
		defer cancel()
		return sqlDB.PingContext(ctx)
	})
	app.RegisterProbe("redis", func() error {
		if cfg := app.Config(); cfg != nil && !cfg.Redis.IsEnabled() {
			return nil
		}
		rc := app.Redis()
		if rc == nil {
			return errors.New("redis unavailable")
		}
		ctx, cancel := probeCtx()
		defer cancel()
		return rc.Ping(ctx).Err()
	})
	app.RegisterProbe("cron", func() error {
		s := app.Cron()
		if s == nil {
			return nil
		}
		if cfg := app.Config(); cfg != nil && !cfg.Cron.Enabled {
			return nil
		}
		if !s.Running() {
			return errors.New("cron scheduler not running")
		}
		return nil
	})
	app.RegisterProbe("queue", func() error {
		if cfg := app.Config(); cfg != nil && !cfg.Queue.IsEnabled() {
			return nil
		}
		q := app.Queue()
		if q == nil {
			return errors.New("queue unavailable")
		}
		if p, ok := q.(queue.Prober); ok {
			ctx, cancel := probeCtx()
			defer cancel()
			return p.Probe(ctx)
		}
		return nil
	})
}
