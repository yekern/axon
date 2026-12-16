package logger

import (
	"fmt"
	"strings"

	"go.uber.org/zap/zapcore"
	gormlogger "gorm.io/gorm/logger"
)

// parseLevel maps a log level string to a zapcore.Level. Empty defaults to
// info.
func parseLevel(s string) (zapcore.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return zapcore.DebugLevel, nil
	case "info", "":
		return zapcore.InfoLevel, nil
	case "warn", "warning":
		return zapcore.WarnLevel, nil
	case "error":
		return zapcore.ErrorLevel, nil
	default:
		return zapcore.InfoLevel, fmt.Errorf("logger: unsupported level %q", s)
	}
}

// parseGormLevel maps a gorm log level string to a gormlogger.LogLevel. Empty
// defaults to warn.
func parseGormLevel(s string) (gormlogger.LogLevel, error) {
	switch strings.ToLower(s) {
	case "silent":
		return gormlogger.Silent, nil
	case "error":
		return gormlogger.Error, nil
	case "warn", "warning", "":
		return gormlogger.Warn, nil
	case "info":
		return gormlogger.Info, nil
	default:
		return gormlogger.Silent, fmt.Errorf("logger: unsupported gorm level %q", s)
	}
}
