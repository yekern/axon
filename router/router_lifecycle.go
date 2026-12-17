package router

import (
	"context"
	"encoding/json"
	"net/http"

	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/logger"
	"go.uber.org/zap"
)

// Handler returns the HTTP handler for this router. Build is deferred until the
// first request when callers obtain Handler before the final bootstrap route
// set is complete, so an early Handler() call cannot freeze routes added by
// finalizeRouter. A failed Build is returned as a 500 response rather than
// panicking in serve; Bootstrap still calls Build explicitly and returns the
// error during startup.
func (r *Router) Handler() http.Handler {
	inner := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.handlerOnce.Do(func() {
			r.handlerErr = r.Build()
			if r.handlerErr == nil {
				r.handler = r.newHTTPHandler()
			}
		})
		if r.handlerErr != nil {
			logger.WithContext(req.Context()).Error("router: build failed", zap.Error(r.handlerErr))
			writeRouterError(w, axonhttp.ErrInternal)
			return
		}
		r.handler.ServeHTTP(w, req)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !r.beginRequest() {
			err := *axonhttp.ErrInternal
			err.HTTP = http.StatusServiceUnavailable
			err.Message = "server is shutting down"
			writeRouterError(w, &err)
			return
		}
		defer r.endRequest()
		inner.ServeHTTP(w, req)
	})
}

// BeginDrain stops accepting new HTTP requests through this router's handler
// and allows WaitActive to wait for in-flight handlers. Safe to call more than
// once; requests arriving after BeginDrain receive 503.
func (r *Router) BeginDrain() {
	r.drainMu.Lock()
	r.draining = true
	r.drainMu.Unlock()
}

func (r *Router) beginRequest() bool {
	r.drainMu.Lock()
	defer r.drainMu.Unlock()
	if r.draining {
		return false
	}
	if r.activeReqs == 0 {
		r.activeZero = make(chan struct{})
	}
	r.activeReqs++
	return true
}

func (r *Router) endRequest() {
	r.drainMu.Lock()
	r.activeReqs--
	if r.activeReqs == 0 && r.activeZero != nil {
		close(r.activeZero)
	}
	r.drainMu.Unlock()
}

// ActiveRequests returns the number of HTTP handler invocations currently in
// flight, including upgraded WebSocket handlers waiting in Run.
func (r *Router) ActiveRequests() int {
	r.drainMu.Lock()
	defer r.drainMu.Unlock()
	return r.activeReqs
}

// WaitActive blocks until all in-flight HTTP handlers return or ctx expires.
// BeginDrain should be called first so no new handlers start while waiting.
func (r *Router) WaitActive(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.drainMu.Lock()
	if r.activeReqs == 0 {
		r.drainMu.Unlock()
		return nil
	}
	zero := r.activeZero
	r.drainMu.Unlock()
	select {
	case <-zero:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Router) newHTTPHandler() http.Handler {
	engine := r.engine
	pre := append([]func(*http.Request){}, r.beforeRouting...)
	maxBody := r.maxBodyBytes
	if len(pre) == 0 && maxBody <= 0 {
		return engine
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				logger.WithContext(req.Context()).Error("router: before-routing panic",
					zap.Any("panic", p), zap.Stack("stack"))
				writeRouterError(w, axonhttp.ErrInternal)
			}
		}()
		if maxBody > 0 {
			if req.Body != nil {
				// Wrap even when Content-Length is already known oversized so
				// Raw routes cannot read unbounded bodies.
				req.Body = http.MaxBytesReader(w, req.Body, maxBody)
			}
			if req.ContentLength > maxBody {
				// Skip pre-routing body parsers (they would waste work). The
				// route-chain size guard rejects with 413 before global
				// middleware (deliberately avoiding CORS/session/log work).
				engine.ServeHTTP(w, req)
				return
			}
		}
		for _, fn := range pre {
			fn(req)
		}
		engine.ServeHTTP(w, req)
	})
}

func writeRouterError(w http.ResponseWriter, err *axonhttp.Error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(err.HTTPStatus())
	_ = json.NewEncoder(w).Encode(axonhttp.ErrorEnvelope(err, "", nil))
}
