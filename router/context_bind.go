package router

import (
	"errors"

	"gorm.io/gorm"

	"github.com/yekern/axon/database"
	axonhttp "github.com/yekern/axon/http"
)

// BindByID loads the model identified by the route parameter param (e.g. "id")
// into dest using the data-layer database.BindByID API and maps errors to the
// framework HTTP errors: missing route param/record -> 404 ErrNotFound; other
// database errors -> an ErrInternal copy carrying the cause. It is the preferred
// router-layer adapter replacing the deprecated database.FromRoute wrapper.
func BindByID[T any](c *Context, repo *database.Repository[T], param string, dest *T) *axonhttp.Error {
	if c == nil || c.Context == nil || repo == nil || dest == nil {
		return axonhttp.ErrInternal
	}
	id := c.Context.Param(param)
	if id == "" {
		return axonhttp.ErrNotFound
	}
	if err := database.BindByID(c.Context, repo, id, dest); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return axonhttp.ErrNotFound
		}
		e := *axonhttp.ErrInternal
		e.Err = err
		return &e
	}
	return nil
}
