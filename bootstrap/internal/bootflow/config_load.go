package bootflow

import (
	"fmt"
	"time"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/configcheck"
	"github.com/yekern/axon/config"
)

func (f *flow) loadConfig() error {
	cfg, err := config.Load(f.opts.ConfigPath, config.WithSections(f.opts.ConfigSections...))
	if err != nil {
		return err
	}
	f.cfg = cfg
	f.cleanupCfg = true
	return nil
}

func (f *flow) configure() error {
	cfg := f.cfg
	// Apply the preset for the loaded env first, then let Configure run and
	// only mark format/output explicit when Configure actually changed them
	// (a callback that only tweaks storage must not disable production's
	// json/file preset).
	cfg.ApplyProductionLogPreset()
	if f.opts.Configure != nil {
		beforeFormat, beforeOutput := cfg.Log.Format, cfg.Log.Output
		if err := f.opts.Configure(cfg); err != nil {
			return fmt.Errorf("bootstrap: configure: %w", err)
		}
		cfg.MarkLogExplicit(cfg.Log.Format != beforeFormat, cfg.Log.Output != beforeOutput)
	}
	// Re-apply the preset against the final app.env (Configure may change it).
	cfg.ApplyProductionLogPreset()
	return nil
}

func (f *flow) configureApplication() error {
	cfg := f.cfg
	app := f.app
	app.SetConfig(cfg)
	app.SetEnv(cfg.App.Env)
	// Config-only safety checks run before any process-global state changes or
	// resource opens (fail fast).
	if err := configcheck.ValidateConfig(cfg); err != nil {
		return err
	}
	appLoc := time.Local
	if cfg.App.Timezone != "" {
		loc, err := time.LoadLocation(cfg.App.Timezone)
		if err != nil {
			return fmt.Errorf("bootstrap: invalid app.timezone %q: %w", cfg.App.Timezone, err)
		}
		appLoc = loc
	}
	if err := app.SetLocation(appLoc); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	if err := app.SetIDStrategy(cfg.App.IDStrategy); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	if err := app.SetSnowflakeNode(cfg.App.SnowflakeNode); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	return nil
}

// applyEnv applies process-level environment validation. T80a keeps the
// Application timezone scoped on the Application (and its DB connections)
// instead of mutating process-global time.Local; Gin mode is applied only when
// an Application begins serving (runtime.BeginServing).
func applyEnv(_ *axon.Application, cfg *config.Config) error {
	if cfg.App.Timezone != "" {
		if _, err := time.LoadLocation(cfg.App.Timezone); err != nil {
			return fmt.Errorf("bootstrap: invalid app.timezone %q: %w", cfg.App.Timezone, err)
		}
	}
	return nil
}
