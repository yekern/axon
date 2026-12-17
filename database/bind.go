package database

import (
	"errors"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	axonhttp "github.com/yekern/axon/http"
)

// FromRoute loads the model identified by the route parameter param (e.g. "id")
// into dest via repo.FirstByID. A missing route parameter or record returns
// http.ErrNotFound; other database errors are returned as an ErrInternal copy
// carrying the underlying error (logged, never leaked to the client).
//
// The database package deliberately depends only on gin + http (never router):
// call it from a handler with gcdb.FromRoute(c.Context, repo, "id", &user).
func FromRoute[T any](gc *gin.Context, repo *Repository[T], param string, dest *T) *axonhttp.Error {
	if gc == nil || gc.Request == nil || repo == nil || dest == nil {
		return axonhttp.ErrInternal
	}
	id := gc.Param(param)
	if id == "" {
		return axonhttp.ErrNotFound
	}
	if err := repo.FirstByID(gc.Request.Context(), id, dest); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return axonhttp.ErrNotFound
		}
		e := *axonhttp.ErrInternal
		e.Err = err
		return &e
	}
	return nil
}
