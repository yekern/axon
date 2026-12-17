package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/yekern/axon/database"
	axonhttp "github.com/yekern/axon/http"
)

type bindItem struct {
	ID   uint `gorm:"primaryKey"`
	Name string
}

func TestRouterBindByIDAdapter(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "bind.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&bindItem{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[bindItem](db)
	item := bindItem{Name: "bound-item"}
	if err := repo.Create(context.Background(), &item); err != nil {
		t.Fatalf("Create: %v", err)
	}

	r := newTestRouter(t)
	r.GET("/items/:id", func(c *Context) {
		var got bindItem
		if e := BindByID(c, repo, "id", &got); e != nil {
			c.Fail(e)
			return
		}
		c.Success(got.Name)
	})
	r.GET("/legacy/:id", func(c *Context) {
		var got bindItem
		if e := database.FromRoute(c.Context, repo, "id", &got); e != nil {
			c.Fail(e)
			return
		}
		c.Success(got.Name)
	})
	r.GET("/missing-param/:id", func(c *Context) {
		var got bindItem
		if e := BindByID(c, repo, "post", &got); e != nil {
			c.Fail(e)
			return
		}
		c.Success(got.Name)
	})

	pathFound := "/items/" + strconv.FormatUint(uint64(item.ID), 10)
	w := doRequest(t, r, http.MethodGet, pathFound)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "bound-item") {
		t.Fatalf("router BindByID found = %d %s", w.Code, w.Body.String())
	}
	w = doRequest(t, r, http.MethodGet, "/legacy/"+strconv.FormatUint(uint64(item.ID), 10))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "bound-item") {
		t.Fatalf("legacy database.FromRoute with gin context = %d %s", w.Code, w.Body.String())
	}
	w = doRequest(t, r, http.MethodGet, "/items/999999999")
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), strconv.Itoa(axonhttp.ErrNotFound.Code)) {
		t.Fatalf("router BindByID missing = %d %s", w.Code, w.Body.String())
	}
	w = doRequest(t, r, http.MethodGet, "/missing-param/1")
	if w.Code != http.StatusNotFound {
		t.Fatalf("router BindByID missing param = %d %s", w.Code, w.Body.String())
	}

	// Nil context/repo/dest are internal errors, never panics.
	if e := BindByID[bindItem](nil, repo, "id", &item); e == nil || e.Code != axonhttp.ErrInternal.Code {
		t.Fatalf("nil context error = %+v", e)
	}
	if e := BindByID[bindItem](&Context{}, repo, "id", &item); e == nil || e.Code != axonhttp.ErrInternal.Code {
		t.Fatalf("nil gin context error = %+v", e)
	}

	// Non-not-found database failure maps to an ErrInternal copy with cause.
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.Close()
	gc, _ := gin.CreateTestContext(httptest.NewRecorder())
	gc.Request = httptest.NewRequest(http.MethodGet, "/items/1", nil)
	gc.Params = gin.Params{{Key: "id", Value: strconv.FormatUint(uint64(item.ID), 10)}}
	rc := &Context{Context: gc}
	e := BindByID(rc, repo, "id", &item)
	if e == nil || e.Code != axonhttp.ErrInternal.Code || e.Err == nil || e == axonhttp.ErrInternal {
		t.Fatalf("db failure mapping = %+v", e)
	}
}
