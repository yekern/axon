package cli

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
	"github.com/yekern/axon/bootstrap/internal/routerwire"
	"github.com/yekern/axon/bootstrap/internal/runtime"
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
			defer runtime.ShutdownBooted()
			return Serve(app)
		},
	}
}

// Serve runs the HTTP server lifecycle for a booted Application.
func Serve(app *axon.Application) error {
	// Bootstrap already seals after providers; call again defensively for
	// manually assembled Applications so runtime setters cannot race serving.
	app.Seal()
	releaseServing, err := runtime.BeginServing(app)
	if err != nil {
		return err
	}
	defer releaseServing()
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

	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	srv := &http.Server{
		Addr:              net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.Server.Port)),
		Handler:           routerwire.StaticHandler(app.Router().Handler(), publicDir),
		ReadTimeout:       time.Duration(cfg.Server.ReadTimeout) * time.Second,
		WriteTimeout:      time.Duration(cfg.Server.WriteTimeout) * time.Second,
		ReadHeaderTimeout: time.Duration(cfg.Server.ReadHeaderTimeout) * time.Second,
		IdleTimeout:       time.Duration(cfg.Server.IdleTimeout) * time.Second,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
	}

	// Cleanup runs exactly once across the signal path and the error path.
	var cleanupOnce sync.Once
	cleanup := func() {
		runtime.CloseApplication(app) // reverse order: ws → cache → redis → database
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
		shutdownServer(srv, app, cancelBase,
			time.Duration(cfg.Server.ShutdownTimeout)*time.Second,
			func() { cleanupOnce.Do(cleanup) })
	}()

	logger.Info("server listening", zap.String("addr", srv.Addr))
	err = srv.ListenAndServe()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		// ListenAndServe failed (e.g. port in use): stop the shutdown goroutine
		// and clean up once before returning.
		close(stop)
		wg.Wait()
		cancelBase()
		cleanupOnce.Do(cleanup)
		return err
	}
	wg.Wait()
	return nil
}

// forcedDrainGrace returns the bounded grace period after shutdown_timeout
// expires and request contexts/connections are force-canceled. It is capped so
// a stuck handler cannot delay resource teardown forever.
func forcedDrainGrace(timeout time.Duration) time.Duration {
	grace := timeout
	if grace < 250*time.Millisecond {
		grace = 250 * time.Millisecond
	}
	if grace > 2*time.Second {
		grace = 2 * time.Second
	}
	return grace
}

// shutdownServer drains the HTTP server and WebSocket hub before running
// cleanup (which closes DB/Redis/cache resources). Policy:
//  1. reject new requests and start closing WebSocket connections;
//  2. wait up to timeout for non-hijacked handlers via srv.Shutdown;
//  3. on timeout cancel every request context and force-close connections;
//  4. wait up to a bounded grace period for active handlers (including
//     upgraded WebSocket handlers) and WebSocket pumps to exit;
//  5. only then run cleanup, so session post-handler Save and handler resource
//     access finish before shared resources close.
func shutdownServer(srv *http.Server, app *axon.Application, cancelBase context.CancelFunc, timeout time.Duration, cleanup func()) {
	if timeout < 0 {
		timeout = 0
	}
	if r := app.Router(); r != nil {
		r.BeginDrain()
	}
	grace := forcedDrainGrace(timeout)

	wsDone := make(chan struct{})
	if ws := app.WebSocket(); ws != nil {
		go func() {
			defer close(wsDone)
			ws.CloseWithTimeout(grace)
		}()
	} else {
		close(wsDone)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	err := srv.Shutdown(ctx)
	cancel()
	if err != nil {
		logger.Error("graceful shutdown", zap.Error(err))
		if cancelBase != nil {
			cancelBase()
		}
		_ = srv.Close()
	}

	waitCtx, waitCancel := context.WithTimeout(context.Background(), grace)
	if r := app.Router(); r != nil {
		if waitErr := r.WaitActive(waitCtx); waitErr != nil {
			active := r.ActiveRequests()
			logger.Error("http shutdown timed out waiting for active handlers; continuing cleanup",
				zap.Int("active_handlers", active),
				zap.Error(waitErr),
				zap.Duration("grace", grace))
		}
	}
	select {
	case <-wsDone:
	case <-waitCtx.Done():
		select {
		case <-wsDone:
		default:
			logger.Error("websocket shutdown timed out", zap.Duration("grace", grace))
		}
	}
	waitCancel()
	if cancelBase != nil {
		cancelBase()
	}
	if cleanup != nil {
		cleanup()
	}
}
