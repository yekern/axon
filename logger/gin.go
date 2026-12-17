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
	// Longer alternatives are listed before shorter suffixes; the key is anchored
	// by a non-identifier boundary in the value patterns so "design"/"assign" do
	// not match "sign".
	sensitiveKey = `(?:(?:[A-Za-z0-9_"'` + "`" + `\[\]]+)\.)?["'` + "`" + `\[]?(?:[A-Za-z0-9]+[-_])*(?:access_token|refresh_token|access[-_]?key|secret[-_]?key|secret[-_]?id|api[-_]?key|apikey|authorization|signature|password|passwd|pwd|secret|token|credential|cookie|sign|sig|phone|mobile)["'` + "`" + `\]]?`
	// Unquoted key=value (query strings, parameterized SQL `password = ?`).
	kvMaskRe = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])(` + sensitiveKey + `\s*=\s*)([^&\s"']+)`)
	// Quoted SQL literals (WHERE `users`.`password` = 'secret') — defense in depth on top
	// of ParamsFilter, which already keeps gorm SQL parameterized.
	kvMaskQuotedRe = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])(` + sensitiveKey + `\s*=\s*)('[^']*'|"[^"]*")`)
	// Header-style credentials (Authorization: Bearer …, Cookie: …, X-API-Key: …).
	headerMaskRe = regexp.MustCompile(`(?i)\b(authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-auth-token|x-access-token|x-csrf-token)\s*:\s*[^\r\n]+`)
)

// Mask redacts sensitive values (credentials, tokens, phone numbers) from a
// log string. Used by the gorm SQL adapter, the access log, and resty's
// internal logger.
func Mask(s string) string {
	if s == "" {
		return s
	}
	s = kvMaskQuotedRe.ReplaceAllString(s, `${1}${2}***`)
	s = kvMaskRe.ReplaceAllString(s, `${1}${2}***`)
	s = headerMaskRe.ReplaceAllString(s, `${1}: ***`)
	return maskPhones(s)
}

// maskPhones masks the middle four digits of standalone 11-digit mobile numbers
// (1[3-9]xxxxxxxxx). Scanning maximal digit runs avoids corrupting longer
// numeric identifiers such as snowflake IDs.
func maskPhones(s string) string {
	b := []byte(s)
	for i := 0; i < len(b); {
		if b[i] < '0' || b[i] > '9' {
			i++
			continue
		}
		j := i
		for j < len(b) && b[j] >= '0' && b[j] <= '9' {
			j++
		}
		if j-i == 11 && b[i] == '1' && b[i+1] >= '3' && b[i+1] <= '9' {
			for k := i + 3; k < i+7; k++ {
				b[k] = '*'
			}
		}
		i = j
	}
	return string(b)
}

// ginWriter routes gin's built-in output into the global logger.
type ginWriter struct{ lvl zapcore.Level }

func (w ginWriter) Write(p []byte) (int, error) {
	msg := strings.TrimSpace(string(p))
	s := loadState()
	if msg == "" || s.global == nil {
		return len(p), nil
	}
	s.global.Log(w.lvl, msg)
	return len(p), nil
}

// RedirectGin routes gin.DefaultWriter/DefaultErrorWriter into the global zap
// logger so gin's route debug and panic output share the same sink. Default
// writer goes to Warn (visible in production), error writer to Error.
func RedirectGin() {
	gin.DefaultWriter = ginWriter{lvl: zapcore.WarnLevel}
	gin.DefaultErrorWriter = ginWriter{lvl: zapcore.ErrorLevel}
}
