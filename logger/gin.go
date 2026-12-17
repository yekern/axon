package logger

import (
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap/zapcore"
)

var (
	// sensitiveKey matches a sensitive column/key name, optionally table-qualified
	// and quoted (users.password, `users`.`password`, "users"."password", [password]).
	sensitiveKey = `(?:(?:[A-Za-z0-9_"'` + "`" + `\[\]]+)\.)?["'` + "`" + `\[]?(?:password|passwd|pwd|secret|token|access_token|refresh_token|api_key|apikey|authorization|cookie|signature|sign|phone|mobile)["'` + "`" + `\]]?`
	// Unquoted key=value (query strings, parameterized SQL `password = ?`).
	kvMaskRe = regexp.MustCompile(`(?i)(` + sensitiveKey + `\s*=\s*)([^&\s"']+)`)
	// Quoted SQL literals (WHERE `users`.`password` = 'secret') — defense in depth on top
	// of ParamsFilter, which already keeps gorm SQL parameterized.
	kvMaskQuotedRe = regexp.MustCompile(`(?i)(` + sensitiveKey + `\s*=\s*)('[^']*'|"[^"]*")`)
	phoneMaskRe    = regexp.MustCompile(`(1[3-9]\d)\d{4}(\d{4})`)
)

// Mask redacts sensitive values (credentials, tokens, phone numbers) from a
// log string. Used by the gorm SQL adapter and the access log.
func Mask(s string) string {
	s = kvMaskQuotedRe.ReplaceAllString(s, `${1}***`)
	s = kvMaskRe.ReplaceAllString(s, `${1}***`)
	s = phoneMaskRe.ReplaceAllString(s, `${1}****${2}`)
	return s
}

// ginWriter routes gin's built-in output into the global logger.
type ginWriter struct{ lvl zapcore.Level }

func (w ginWriter) Write(p []byte) (int, error) {
	msg := strings.TrimSpace(string(p))
	if msg == "" || global == nil {
		return len(p), nil
	}
	global.Log(w.lvl, msg)
	return len(p), nil
}

// RedirectGin routes gin.DefaultWriter/DefaultErrorWriter into the global zap
// logger so gin's route debug and panic output share the same sink. Default
// writer goes to Warn (visible in production), error writer to Error.
func RedirectGin() {
	gin.DefaultWriter = ginWriter{lvl: zapcore.WarnLevel}
	gin.DefaultErrorWriter = ginWriter{lvl: zapcore.ErrorLevel}
}
