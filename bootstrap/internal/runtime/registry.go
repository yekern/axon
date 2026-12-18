// Package runtime owns bootstrap's process-global lifecycle and serving
// coordination state. It must not import the public bootstrap package.
package runtime

import (
	"sync"

	"github.com/yekern/axon"
	"github.com/yekern/axon/logger"
)

var (
	// bootMu serializes process-global bootstrap mutations (logger, tracing,
	// database globals, active Application, Gin serving mode).
	bootMu sync.Mutex

	// Global-state ownership epoch: a failed boot may restore its snapshot
	// only while it still owns the globals it changed.
	globalOwnershipMu sync.Mutex
	globalEpoch       uint64

	activeMu  sync.RWMutex
	activeApp *axon.Application
	// fallbackApp stores package-level compatibility hooks/probes registered
	// when no Application is active (for example a bootless business command).
	fallbackApp = axon.NewApplication("bootstrap-fallback", "")
)

// LockBoot serializes process-global bootstrap mutations and returns the
// matching unlock function.
func LockBoot() func() {
	bootMu.Lock()
	return bootMu.Unlock
}

// ClaimGlobalEpoch increments and returns the global ownership epoch.
func ClaimGlobalEpoch() uint64 {
	globalOwnershipMu.Lock()
	globalEpoch++
	epoch := globalEpoch
	globalOwnershipMu.Unlock()
	return epoch
}

// OwnsGlobalEpoch reports whether epoch is still the current ownership epoch.
func OwnsGlobalEpoch(epoch uint64) bool {
	globalOwnershipMu.Lock()
	defer globalOwnershipMu.Unlock()
	return globalEpoch == epoch
}

// ActivateApplication installs app as the current active Application and
// returns the previous active Application (ignoring a closed previous app).
func ActivateApplication(app *axon.Application) *axon.Application {
	activeMu.Lock()
	prev := activeApp
	if prev != nil && prev.Closed() {
		prev = nil
	}
	activeApp = app
	activeMu.Unlock()
	return prev
}

// RestoreActiveApplication restores prev only if app is still the active app.
func RestoreActiveApplication(app, prev *axon.Application) {
	activeMu.Lock()
	if activeApp == app {
		if prev != nil && prev.Closed() {
			prev = nil
		}
		activeApp = prev
	}
	activeMu.Unlock()
}

// ClearActiveApplication clears app when it is still the active Application.
func ClearActiveApplication(app *axon.Application) {
	activeMu.Lock()
	if activeApp == app {
		activeApp = nil
	}
	activeMu.Unlock()
}

// CurrentActiveApplication returns the current non-closed active Application.
func CurrentActiveApplication() *axon.Application {
	activeMu.RLock()
	app := activeApp
	activeMu.RUnlock()
	if app != nil && app.Closed() {
		activeMu.Lock()
		if activeApp == app {
			activeApp = nil
		}
		activeMu.Unlock()
		return nil
	}
	return app
}

// LifecycleApplication returns the active Application, or the fallback
// lifecycle used by bootless commands.
func LifecycleApplication() *axon.Application {
	if app := CurrentActiveApplication(); app != nil {
		return app
	}
	return fallbackApplication()
}

// fallbackApplication returns a live fallback lifecycle, replacing a closed
// one so consecutive bootless commands each get their own close hooks.
func fallbackApplication() *axon.Application {
	activeMu.Lock()
	defer activeMu.Unlock()
	if fallbackApp.Closed() {
		fallbackApp = axon.NewApplication("bootstrap-fallback", "")
	}
	return fallbackApp
}

// OnClose is the package-level compatibility shim for registering a close hook.
func OnClose(fn func()) { LifecycleApplication().OnClose(fn) }

// RegisterProbe is the package-level compatibility shim for readiness probes.
func RegisterProbe(name string, fn func() error) {
	LifecycleApplication().RegisterProbe(name, fn)
}

// CloseApplication closes app and clears it from the active slot if current.
func CloseApplication(app *axon.Application) {
	if app == nil {
		return
	}
	app.Close()
	ClearActiveApplication(app)
}

// RunCloseHooks closes the active Application (if any) and the fallback
// lifecycle. Hooks are consumed, so repeated calls are no-ops; the fallback
// lifecycle is replaced after closing so later bootless commands can register
// hooks again.
func RunCloseHooks() {
	if app := CurrentActiveApplication(); app != nil {
		CloseApplication(app)
	}
	activeMu.Lock()
	fb := fallbackApp
	activeMu.Unlock()
	fb.Close()
	activeMu.Lock()
	if fallbackApp == fb {
		fallbackApp = axon.NewApplication("bootstrap-fallback", "")
	}
	activeMu.Unlock()
}

// ShutdownBooted tears down a booted app for non-serve commands: close hooks
// are consumed (idempotent) and logger sinks are flushed.
func ShutdownBooted() {
	RunCloseHooks()
	logger.Sync()
}

// RunProbes runs the active Application's readiness probes, or the fallback
// lifecycle when no Application is active.
func RunProbes() map[string]error {
	if app := CurrentActiveApplication(); app != nil {
		return app.RunProbes()
	}
	return fallbackApplication().RunProbes()
}
