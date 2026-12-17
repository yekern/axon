package assemble

import (
	"fmt"

	"go.uber.org/zap"

	"github.com/yekern/axon/event"
	"github.com/yekern/axon/httpclient"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/tracing"
)

func (a *Assembler) setupHTTPQueueEvent() error {
	cfg := a.cfg
	opts := a.opts
	app := a.app

	// outbound HTTP client (timeouts/retries/pool/TLS; tracing transport is
	// attached after providers via OnHTTPClient).
	hc := opts.HTTPClient
	if hc == nil {
		hc = httpclient.New(cfg.HttpClient, app.Logger())
	}
	app.SetHTTPClient(hc)
	// Close both the built client and any provider override.
	app.OnClose(func() {
		if client := app.HTTPClient(); client != nil && client != hc {
			client.CloseIdleConnections()
		}
	})
	app.OnClose(func() { hc.CloseIdleConnections() })

	// queue (reuses the redis client; T14 adds rocketmq/rabbitmq/nsq drivers).
	var q queue.Queue
	if opts.Queue != nil {
		q = opts.Queue
	} else if cfg.Queue.IsEnabled() {
		if err := queue.CheckProduction(cfg.Queue, cfg.App.Env); err != nil {
			return fmt.Errorf("bootstrap: queue: %w", err)
		}
		if cfg.App.Env == "production" {
			switch cfg.Queue.Driver {
			case "nsq", "rocketmq":
				app.Logger().Warn("queue driver is experimental: local real-broker integration regression passed (T90), but cross-host fault injection and long-term production stability require independent acceptance",
					zap.String("queue.driver", cfg.Queue.Driver))
			}
		}
		var err error
		q, err = queue.NewWithDeps(cfg.Queue, queue.Deps{Redis: app.Redis(), DB: app.DB(), Env: cfg.App.Env}, opts.QueueDrivers...)
		if err != nil {
			return fmt.Errorf("bootstrap: queue: %w", err)
		}
	}
	if q != nil {
		// Wrap before event/notification consume the queue so those paths are
		// traced too (no-op unchanged when tracing is disabled).
		if a.traceInst != nil && a.traceInst.Enabled() {
			q = tracing.OnQueue(q)
		}
		app.SetQueue(q)
		app.OnClose(func() {
			if cur := app.Queue(); cur != nil && !sameInstance(cur, q) {
				_ = cur.Close()
			}
		})
		app.OnClose(func() { _ = q.Close() })
	}

	// event dispatcher (bridged to <app>.events via the queue).
	dispatcher := opts.EventDispatcher
	if dispatcher == nil {
		if q != nil {
			dispatcher = event.NewDispatcher(event.WithQueue(q, cfg.App.Name+".events"))
		} else {
			dispatcher = event.NewDispatcher()
		}
		a.defaults.Dispatcher = dispatcher
	}
	app.SetEventDispatcher(dispatcher)
	app.OnClose(func() {
		if d := app.EventDispatcher(); d != nil && d != dispatcher {
			d.Close()
		}
	})
	app.OnClose(func() { dispatcher.Close() })
	return nil
}
