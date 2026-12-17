// Package minimal provides a lightweight HTTP API runtime that depends only on
// config, logger, gin and the standard library. It intentionally does not
// assemble Redis, JWT, i18n, Storage, Queue, Mail, SMS or cloud SDK drivers;
// use the full bootstrap package when those abilities are needed - T83.
package minimal

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
)

// Options configures a minimal API application.
type Options struct {
	Name           string
	Version        string
	ConfigPath     string
	ConfigSections []config.SectionSpec
	Configure      func(cfg *config.Config) error
	// Register mounts business routes on the gin engine after the built-in
	// /healthz and /readyz routes.
	Register func(engine *gin.Engine) error
	// Middlewares are appended to gin.Recovery() before routes are registered.
	Middlewares []gin.HandlerFunc
}

// App is a minimal HTTP application with graceful shutdown.
type App struct {
	opts   Options
	cfg    *config.Config
	log    *zap.Logger
	engine *gin.Engine
	server *http.Server

	closeOnce sync.Once
}

// New loads config, initializes logging, registers routes and builds the HTTP
// server without opening any optional backend connections.
func New(opts Options) (*App, error) {
	cfg, err := loadConfig(opts)
	if err != nil {
		return nil, err
	}
	if err := logger.Init(cfg.Log); err != nil {
		return nil, fmt.Errorf("minimal: logger: %w", err)
	}
	app := &App{opts: opts, cfg: cfg, log: logger.L()}
	if app.opts.Name == "" {
		app.opts.Name = cfg.App.Name
	}
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	engine.Use(gin.Recovery())
	for _, mw := range opts.Middlewares {
		if mw != nil {
			engine.Use(mw)
		}
	}
	engine.GET("/healthz", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	engine.GET("/readyz", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	if opts.Register != nil {
		if err := opts.Register(engine); err != nil {
			logger.Sync()
			return nil, fmt.Errorf("minimal: register routes: %w", err)
		}
	}
	serverCfg := cfg.Server
	app.server = &http.Server{
		Addr:              net.JoinHostPort(serverCfg.Host, strconv.Itoa(serverCfg.Port)),
		Handler:           engine,
		ReadTimeout:       seconds(serverCfg.ReadTimeout),
		WriteTimeout:      seconds(serverCfg.WriteTimeout),
		ReadHeaderTimeout: seconds(serverCfg.ReadHeaderTimeout),
		IdleTimeout:       seconds(serverCfg.IdleTimeout),
	}
	app.engine = engine
	return app, nil
}

func loadConfig(opts Options) (*config.Config, error) {
	var cfg *config.Config
	var err error
	if len(opts.ConfigSections) > 0 {
		cfg, err = config.Load(opts.ConfigPath, config.WithSections(opts.ConfigSections...))
	} else {
		cfg, err = config.Load(opts.ConfigPath)
	}
	if err != nil {
		return nil, fmt.Errorf("minimal: config: %w", err)
	}
	cfg.ApplyProductionLogPreset()
	if opts.Configure != nil {
		beforeFormat, beforeOutput := cfg.Log.Format, cfg.Log.Output
		if err := opts.Configure(cfg); err != nil {
			return nil, fmt.Errorf("minimal: configure: %w", err)
		}
		cfg.MarkLogExplicit(cfg.Log.Format != beforeFormat, cfg.Log.Output != beforeOutput)
	}
	cfg.ApplyProductionLogPreset()
	if cfg.Server.Port < 0 || cfg.Server.Port > 65535 {
		return nil, fmt.Errorf("minimal: invalid server.port %d", cfg.Server.Port)
	}
	return cfg, nil
}

func seconds(n int) time.Duration {
	if n <= 0 {
		return 0
	}
	return time.Duration(n) * time.Second
}

// Engine returns the underlying gin engine (for tests or advanced route setup).
func (a *App) Engine() *gin.Engine { return a.engine }

// Handler returns the HTTP handler.
func (a *App) Handler() http.Handler { return a.engine }

// Config returns the loaded configuration.
func (a *App) Config() *config.Config { return a.cfg }

// Logger returns the application logger.
func (a *App) Logger() *zap.Logger { return a.log }

// Name returns the configured application name.
func (a *App) Name() string { return a.opts.Name }

// Run serves HTTP until ctx is canceled or the listener fails. On cancellation
// it performs a bounded graceful shutdown and returns nil.
func (a *App) Run(ctx context.Context) error {
	if a == nil || a.server == nil {
		return errors.New("minimal: nil application")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	errCh := make(chan error, 1)
	go func() {
		err := a.server.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errCh <- err
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		timeout := seconds(a.cfg.Server.ShutdownTimeout)
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		_ = a.server.Shutdown(shutdownCtx)
		return <-errCh
	}
}

// Close releases resources (idempotent).
func (a *App) Close() error {
	if a == nil {
		return nil
	}
	var err error
	a.closeOnce.Do(func() {
		if a.server != nil {
			err = a.server.Close()
		}
		logger.Sync()
	})
	return err
}

// Run builds a minimal app and serves it until SIGINT/SIGTERM.
func Run(opts Options) error {
	app, err := New(opts)
	if err != nil {
		return err
	}
	defer func() { _ = app.Close() }()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return app.Run(ctx)
}
