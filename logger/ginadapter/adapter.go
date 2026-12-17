// Package ginadapter installs gin's default writers into the Axon logger.
// It is kept outside the core logger package so packages that only log (for
// example database/config/crypt) do not pull gin into their dependency graph.
package ginadapter

import (
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/yekern/axon/logger"
)

type writer struct {
	l     *zap.Logger
	level zapcore.Level
}

func (w writer) Write(p []byte) (int, error) {
	msg := strings.TrimSpace(string(p))
	if msg == "" {
		return len(p), nil
	}
	l := w.l
	if l == nil {
		l = logger.L()
	}
	l.Log(w.level, msg)
	return len(p), nil
}

// Install routes gin.DefaultWriter/DefaultErrorWriter into l (warn/error).
// A nil logger resolves logger.L() dynamically on each write, matching the
// historical global behavior.
func Install(l *zap.Logger) {
	gin.DefaultWriter = writer{l: l, level: zapcore.WarnLevel}
	gin.DefaultErrorWriter = writer{l: l, level: zapcore.ErrorLevel}
}

// Redirect installs gin's default writers against the current global logger.
func Redirect() {
	Install(nil)
}

func init() {
	// Register the deprecated logger.RedirectGin shim without making the core
	// logger package import gin.
	logger.SetGinRedirect(Redirect)
}
