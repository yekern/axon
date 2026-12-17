package logger

import "sync"

var (
	ginRedirectMu sync.RWMutex
	ginRedirect   func()
)

// SetGinRedirect installs the optional gin writer adapter hook used by the
// deprecated RedirectGin shim. The logger/ginadapter package registers this in
// its init; keeping the hook here avoids importing gin from the core logger.
func SetGinRedirect(fn func()) {
	ginRedirectMu.Lock()
	ginRedirect = fn
	ginRedirectMu.Unlock()
}

// RedirectGin routes gin.DefaultWriter/DefaultErrorWriter into the global zap
// logger.
//
// Deprecated: import github.com/yekern/axon/logger/ginadapter and call
// ginadapter.Redirect (bootstrap does this automatically). This shim delegates
// to the registered adapter and is a no-op if the adapter package is not linked.
func RedirectGin() {
	ginRedirectMu.RLock()
	fn := ginRedirect
	ginRedirectMu.RUnlock()
	if fn != nil {
		fn()
	}
}
