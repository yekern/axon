package bootstrap

import (
	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/runtime"
)

// OnClose is the package-level compatibility shim for registering a close hook.
// It targets the currently active Application (the app being bootstrapped or
// the most recently bootstrapped one); with no active Application it targets a
// fallback lifecycle used by bootless commands. New code should prefer
// Application.OnClose so multiple applications stay isolated.
func OnClose(fn func()) { runtime.OnClose(fn) }

// RegisterProbe is the package-level compatibility shim for readiness probes.
// It targets the active Application when present, otherwise the fallback lifecycle.
func RegisterProbe(name string, fn func() error) { runtime.RegisterProbe(name, fn) }

// RunCloseHooks executes the active Application's close hooks in reverse order
// (or the fallback lifecycle when no Application is active). Hooks are consumed,
// so repeated calls are no-ops.
func RunCloseHooks() { runtime.RunCloseHooks() }

// RunProbes runs the active Application's readiness probes (or the fallback
// lifecycle when none is active), returning failures keyed by name.
func RunProbes() map[string]error { return runtime.RunProbes() }

// closeApplication and shutdownBooted are thin package-internal delegates retained
// until the CLI command layer is moved in T106.
func closeApplication(app *axon.Application) { runtime.CloseApplication(app) }

func shutdownBooted() { runtime.ShutdownBooted() }
