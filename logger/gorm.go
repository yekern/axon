package logger

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/zap"
	gormlogger "gorm.io/gorm/logger"
)

// GormAdapter implements gormlogger.Interface, routing gorm SQL/errors through
// the global zap logger. Slow queries (over the threshold) are logged at Warn,
// normal SQL at Debug (gated by the gorm level), errors at Error. SQL
// parameter masking is always on.
type GormAdapter struct {
	level         gormlogger.LogLevel
	slowThreshold time.Duration
}

// NewGormAdapter builds a gorm logger adapter. level is silent|error|warn|info;
// slowSQLMS is the slow-query threshold in milliseconds (0 disables the slow
// path).
func NewGormAdapter(level string, slowSQLMS int) (*GormAdapter, error) {
	lvl, err := parseGormLevel(level)
	if err != nil {
		return nil, err
	}
	// gorm's Scan() swaps to a Recorder logger whose ParamsFilter delegates to
	// this package-global hook; keep it parameterized so scan paths cannot log
	// interpolated values even though our adapter implements ParamsFilter.
	gormlogger.RecorderParamsFilter = func(_ context.Context, sql string, _ ...any) (string, []any) {
		return sql, nil
	}
	return &GormAdapter{
		level:         lvl,
		slowThreshold: time.Duration(slowSQLMS) * time.Millisecond,
	}, nil
}

// LogMode returns a copy with the level changed.
func (g *GormAdapter) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	n := *g
	n.level = level
	return &n
}

// Info logs an informational message from gorm.
func (g *GormAdapter) Info(ctx context.Context, msg string, data ...any) {
	if g.level >= gormlogger.Info {
		WithContext(ctx).Info(Mask(fmt.Sprintf(msg, data...)))
	}
}

// Warn logs a warning from gorm.
func (g *GormAdapter) Warn(ctx context.Context, msg string, data ...any) {
	if g.level >= gormlogger.Warn {
		WithContext(ctx).Warn(Mask(fmt.Sprintf(msg, data...)))
	}
}

// Error logs an error from gorm.
func (g *GormAdapter) Error(ctx context.Context, msg string, data ...any) {
	if g.level >= gormlogger.Error {
		WithContext(ctx).Error(Mask(fmt.Sprintf(msg, data...)))
	}
}

// ParamsFilter keeps gorm from interpolating parameter values into the SQL it
// hands to Trace: the SQL is logged with ? placeholders and the values are
// dropped. This guarantees sensitive values never reach the log regardless of
// Mask, on every path (error, slow, debug).
func (g *GormAdapter) ParamsFilter(_ context.Context, sql string, _ ...any) (string, []any) {
	return sql, nil
}

// Trace logs a single SQL execution, classifying it by outcome and duration.
func (g *GormAdapter) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if g.level <= gormlogger.Silent {
		return
	}
	elapsed := time.Since(begin)
	switch {
	case err != nil && g.level >= gormlogger.Error:
		sql, rows := fc()
		WithContext(ctx).Error("gorm error",
			zap.String("sql", Mask(sql)),
			zap.Int64("rows", rows),
			zap.Duration("elapsed", elapsed),
			zap.String("error", Mask(err.Error())))
	case g.slowThreshold > 0 && elapsed > g.slowThreshold && g.level >= gormlogger.Warn:
		sql, rows := fc()
		WithContext(ctx).Warn("slow sql",
			zap.String("sql", Mask(sql)),
			zap.Int64("rows", rows),
			zap.Duration("elapsed", elapsed))
	case g.level >= gormlogger.Info:
		sql, rows := fc()
		WithContext(ctx).Debug("gorm sql",
			zap.String("sql", Mask(sql)),
			zap.Int64("rows", rows),
			zap.Duration("elapsed", elapsed))
	}
}
