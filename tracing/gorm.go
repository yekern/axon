package tracing

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"

	"github.com/yekern/axon/logger"
)

const gormCallbackPrefix = "axon:tracing:"

// OnGorm instruments a gorm connection with client spans around SQL callbacks
// (create/query/update/delete/row/raw). It replaces each built-in SQL callback
// with a wrapper that defers span.End (panic-safe) and is idempotent per
// connection; it is a no-op when tracing is disabled.
func OnGorm(db *gorm.DB) {
	if db == nil || db.Callback() == nil || !Enabled() {
		return
	}
	cb := db.Callback()
	instrumentGormProcessor(cb.Create().Get, cb.Create().Replace, func(marker string) error {
		return cb.Create().Register(marker, func(*gorm.DB) {})
	}, "gorm:create", "create")
	instrumentGormProcessor(cb.Query().Get, cb.Query().Replace, func(marker string) error {
		return cb.Query().Register(marker, func(*gorm.DB) {})
	}, "gorm:query", "query")
	instrumentGormProcessor(cb.Update().Get, cb.Update().Replace, func(marker string) error {
		return cb.Update().Register(marker, func(*gorm.DB) {})
	}, "gorm:update", "update")
	instrumentGormProcessor(cb.Delete().Get, cb.Delete().Replace, func(marker string) error {
		return cb.Delete().Register(marker, func(*gorm.DB) {})
	}, "gorm:delete", "delete")
	instrumentGormProcessor(cb.Row().Get, cb.Row().Replace, func(marker string) error {
		return cb.Row().Register(marker, func(*gorm.DB) {})
	}, "gorm:row", "row")
	instrumentGormProcessor(cb.Raw().Get, cb.Raw().Replace, func(marker string) error {
		return cb.Raw().Register(marker, func(*gorm.DB) {})
	}, "gorm:raw", "raw")
}

func instrumentGormProcessor(
	get func(string) func(*gorm.DB),
	replace func(string, func(*gorm.DB)) error,
	addMarker func(marker string) error,
	builtin, op string,
) {
	marker := gormCallbackPrefix + "wrapped:" + op
	if get(marker) != nil {
		return
	}
	orig := get(builtin)
	if orig == nil {
		return
	}
	if err := replace(builtin, wrapGorm(op, orig)); err != nil {
		return
	}
	// Marker callback keeps the wrapper idempotent; it is a bare no-op
	// appended to the processor (negligible compared to the SQL operation).
	_ = addMarker(marker)
}

func wrapGorm(op string, next func(*gorm.DB)) func(*gorm.DB) {
	return func(db *gorm.DB) {
		if db == nil || db.Statement == nil {
			next(db)
			return
		}
		ctx := db.Statement.Context
		if ctx == nil {
			ctx = context.Background()
		}
		attrs := []attribute.KeyValue{attribute.String("db.operation", op)}
		if db.Dialector != nil {
			attrs = append(attrs, attribute.String("db.system", db.Dialector.Name()))
		}
		ctx, span := Tracer().Start(ctx, "gorm."+op,
			trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(attrs...))
		db.Statement.Context = ctx
		defer func() {
			if p := recover(); p != nil {
				span.RecordError(fmt.Errorf("panic: %v", p))
				span.SetStatus(codes.Error, "panic")
				setGormAttrs(db, span)
				span.End()
				panic(p)
			}
			setGormAttrs(db, span)
			if db.Error != nil {
				masked := logger.Mask(db.Error.Error())
				span.RecordError(errors.New(masked))
				span.SetStatus(codes.Error, masked)
			}
			span.End()
		}()
		next(db)
	}
}

func setGormAttrs(db *gorm.DB, span trace.Span) {
	attrs := make([]attribute.KeyValue, 0, 3)
	if db.Statement.Table != "" {
		attrs = append(attrs, attribute.String("db.sql.table", db.Statement.Table))
	}
	if sql := db.Statement.SQL.String(); sql != "" {
		attrs = append(attrs, attribute.String("db.statement", logger.Mask(sql)))
	}
	attrs = append(attrs, attribute.Int64("db.rows_affected", db.RowsAffected))
	span.SetAttributes(attrs...)
}
