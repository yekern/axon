package bootstrap

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	"github.com/yekern/axon"
	"github.com/yekern/axon/logger"
)

func newServeCmd(boot func() (*axon.Application, error)) *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "start the HTTP server",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := boot()
			if err != nil {
				return err
			}
			defer shutdownBooted()
			return serve(app)
		},
	}
}

func serve(app *axon.Application) error {
	cfg := app.Config()
	// Start scheduled jobs with the server; Stop is a close hook registered in
	// assemble and runs during cleanup below.
	if c := app.Cron(); c != nil {
		c.Start()
	}
	publicDir := cfg.Vite.PublicDir
	if publicDir == "" {
		publicDir = "public"
	}

	srv := &http.Server{
		Addr:              net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.Server.Port)),
		Handler:           staticHandler(app.Router().Handler(), publicDir),
		ReadTimeout:       time.Duration(cfg.Server.ReadTimeout) * time.Second,
		WriteTimeout:      time.Duration(cfg.Server.WriteTimeout) * time.Second,
		ReadHeaderTimeout: time.Duration(cfg.Server.ReadHeaderTimeout) * time.Second,
		IdleTimeout:       time.Duration(cfg.Server.IdleTimeout) * time.Second,
	}

	// Cleanup runs exactly once across the signal path and the error path.
	var cleanupOnce sync.Once
	cleanup := func() {
		closeApplication(app) // reverse order: ws → cache → redis → database
		logger.Sync()
	}

	// Register signal handling before ListenAndServe so there is no window where
	// SIGINT/SIGTERM uses the default (killing without graceful shutdown).
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sig)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-sig:
		case <-stop:
			return // server already failed; cleanup runs on the main path
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.Server.ShutdownTimeout)*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			logger.Error("graceful shutdown", zap.Error(err))
			// Shutdown timed out: force-close remaining connections so close
			// hooks do not tear down shared resources under live handlers.
			_ = srv.Close()
		}
		cleanupOnce.Do(cleanup)
	}()

	logger.Info("server listening", zap.String("addr", srv.Addr))
	err := srv.ListenAndServe()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		// ListenAndServe failed (e.g. port in use): stop the shutdown goroutine
		// and clean up once before returning.
		close(stop)
		wg.Wait()
		cleanupOnce.Do(cleanup)
		return err
	}
	wg.Wait()
	return nil
}
