package bootflow

import (
	"fmt"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/assemble"
	bootoptions "github.com/yekern/axon/bootstrap/options"
	"github.com/yekern/axon/config"
)

func runProviders(app *axon.Application, opts bootoptions.Options) error {
	for i, p := range opts.Providers {
		if err := p(app); err != nil {
			return fmt.Errorf("bootstrap: provider %d: %w", i, err)
		}
	}
	return nil
}

func rebindDefaults(app *axon.Application, cfg *config.Config, defaults assemble.Defaults) {
	// Rebind built-in orchestrators to the final ability instances so provider
	// options (Options.Queue/Mailer/SMS/WebSocket) take effect. Custom
	// dispatchers/notifiers installed via Options are left untouched.
	if defaults.Dispatcher != nil && app.EventDispatcher() == defaults.Dispatcher {
		if q := app.Queue(); q != nil {
			defaults.Dispatcher.SetQueue(q, cfg.App.Name+".events")
		}
	}
	if defaults.Notifier != nil && app.Notifier() == defaults.Notifier {
		defaults.Notifier.Rebind(app.Mailer(), app.SMS(), app.WebSocket(), app.Queue())
		defaults.Notifier.SetDefaultDedupStore(app.Cache(), 0)
	}
}
