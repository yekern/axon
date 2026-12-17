package bootflow

import (
	"fmt"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/logger/ginadapter"
	"github.com/yekern/axon/tracing"
)

func (f *flow) installLogger() error {
	app := f.app
	logInst, err := logger.New(f.cfg.Log)
	if err != nil {
		return err
	}
	f.appLoggerInst = logInst
	f.loggerInited = true
	logger.Install(logInst)
	app.OnClose(func() {
		logInst.Sync()
		logger.RemoveInstance(logInst)
	})
	ginadapter.Redirect() // gin DefaultWriter/ErrorWriter share the zap sink (logger.md §2)
	f.ginRedirected = true
	app.SetLogger(logInst.Logger())
	if f.opts.Logger != nil {
		if err := app.SetLogger(f.opts.Logger); err != nil {
			return err
		}
	}
	return nil
}

func (f *flow) installTracing() error {
	tcfg := f.cfg.Tracing
	if tcfg.ServiceName == "" {
		tcfg.ServiceName = f.cfg.App.Name
	}
	traceInst, err := tracing.New(tcfg)
	if err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	f.traceInst = traceInst
	if traceInst.Enabled() {
		tracing.Install(traceInst)
	}
	f.app.OnClose(func() {
		tracing.RemoveInstance(traceInst)
		traceInst.Shutdown()
	})
	return nil
}

func (f *flow) installTracingHooks() {
	if f.traceInst == nil || !f.traceInst.Enabled() {
		return
	}
	if m := f.app.Database(); m != nil {
		for _, name := range m.Names() {
			tracing.OnGorm(m.DB(name))
		}
	}
	if hc := f.app.HTTPClient(); hc != nil {
		tracing.OnHTTPClient(hc.HTTPClient())
	}
}
