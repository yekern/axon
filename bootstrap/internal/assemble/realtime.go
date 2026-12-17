package assemble

import (
	"errors"
	"strings"

	"go.uber.org/zap"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/cron"
	"github.com/yekern/axon/notification"
	"github.com/yekern/axon/websocket"
)

func (a *Assembler) setupRealtime() error {
	cfg := a.cfg
	opts := a.opts
	app := a.app
	c := app.Cache()

	// cron scheduler (started by the serve command; lock uses the cache
	// backend). Stays constructible when disabled so providers can register
	// jobs regardless of the enabled flag.
	scheduler := opts.Cron
	if scheduler == nil {
		if cfg.Cron.Enabled && cfg.Cron.LockTTL > 0 {
			if _, ok := c.(cache.DistributedLockStore); !ok {
				if cfg.App.Env == "production" {
					return errors.New("bootstrap: cron distributed lock requires a multi-instance cache backend (redis or database) in production")
				}
				app.Logger().Warn("cron: distributed lock requires a multi-instance cache backend (redis or database); memory/ristretto is single-instance only",
					zap.String("cache.driver", cfg.Cache.Driver))
			}
		}
		scheduler = cron.NewWithLocation(cfg.Cron, app.Logger(), c, app.Location())
	}
	app.SetCron(scheduler)
	app.OnClose(func() {
		if s := app.Cron(); s != nil && s != scheduler {
			s.Stop()
		}
	})
	app.OnClose(func() { scheduler.Stop() })

	// websocket hub (redis bus when enabled and available).
	wsMgr := opts.WebSocket
	if wsMgr != nil {
		app.SetWebSocket(wsMgr)
	} else if cfg.WS.IsEnabled() {
		var bus websocket.Bus
		if cfg.WS.BusEnabled && app.Redis() != nil {
			channel := strings.TrimSpace(cfg.WS.BusChannel)
			if channel == "" {
				appName := strings.TrimSpace(app.Name())
				if appName == "" {
					appName = cfg.App.Name
				}
				channel = websocket.DefaultBusChannel(appName, cfg.App.Env)
			}
			bus = websocket.NewRedisBus(app.Redis(), channel)
		}
		wsMgr = websocket.NewManager(cfg.WS, bus)
		app.SetWebSocket(wsMgr)
	}
	if wsMgr != nil {
		app.OnClose(func() {
			if m := app.WebSocket(); m != nil && m != wsMgr {
				m.Close()
			}
		})
		app.OnClose(func() { wsMgr.Close() })
	}

	// notification orchestrator (mail/sms/websocket + queue for async; cache
	// backing per-channel delivery dedup is rebound after providers).
	notifier := opts.Notifier
	if notifier == nil {
		notifier = notification.New(app.Mailer(), app.SMS(), wsMgr, app.Queue())
		a.defaults.Notifier = notifier
	}
	app.SetNotifier(notifier)
	return nil
}
