package database

import (
	"context"
	"errors"
	"reflect"

	"gorm.io/gorm"

	"github.com/yekern/axon/support/apierror"
)

// ErrInvalidBind is returned by BindByID for nil/missing binding arguments.
var ErrInvalidBind = errors.New("database: invalid bind argument")

// RouteContext is the neutral HTTP route parameter surface needed by the
// compatibility FromRoute wrapper. *gin.Context satisfies it (Param plus
// context.Context), while database itself imports neither gin nor net/http.
type RouteContext interface {
	context.Context
	Param(key string) string
}

// BindByID loads the model identified by id into dest via repo.FirstByID.
// It is the pure data-layer API: missing records return gorm.ErrRecordNotFound
// unchanged, and callers map that error to their transport (e.g. router.BindByID
// maps to HTTP 404). Nil arguments or an empty id return ErrInvalidBind.
func BindByID[T any](ctx context.Context, repo *Repository[T], id string, dest *T) error {
	if ctx == nil || repo == nil || dest == nil || id == "" {
		return ErrInvalidBind
	}
	return repo.FirstByID(ctx, id, dest)
}

// FromRoute loads the model identified by the route parameter param (e.g. "id")
// into dest via BindByID. A missing route parameter or record returns
// apierror.ErrNotFound; other binding/database errors are returned as an
// ErrInternal copy carrying the underlying cause (logged, never leaked).
//
// Deprecated: bind route parameters at the router/HTTP adapter layer with
// router.BindByID(c, repo, param, dest), or call database.BindByID with a
// neutral RouteContext/context. This wrapper is kept for compatibility and
// delegates to the pure BindByID API.
func FromRoute[T any](gc RouteContext, repo *Repository[T], param string, dest *T) *apierror.Error {
	if isNilRouteContext(gc) || repo == nil || dest == nil {
		return apierror.ErrInternal
	}
	id := gc.Param(param)
	if id == "" {
		return apierror.ErrNotFound
	}
	if err := BindByID(gc, repo, id, dest); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apierror.ErrNotFound
		}
		e := *apierror.ErrInternal
		e.Err = err
		return &e
	}
	return nil
}

func isNilRouteContext(rc RouteContext) bool {
	if rc == nil {
		return true
	}
	v := reflect.ValueOf(rc)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}
