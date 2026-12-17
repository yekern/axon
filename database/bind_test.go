package database_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/database"
	axonhttp "github.com/yekern/axon/http"
)

func TestFromRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	database.SetIDStrategy("snowflake")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[user](db)
	alice := user{Name: "alice", Age: 30}
	if err := repo.Create(context.Background(), &alice); err != nil {
		t.Fatalf("Create: %v", err)
	}

	newCtx := func(id string) *gin.Context {
		gc, _ := gin.CreateTestContext(httptest.NewRecorder())
		gc.Request = httptest.NewRequest(http.MethodGet, "/users/x", nil)
		if id != "" {
			gc.Params = gin.Params{{Key: "id", Value: id}}
		}
		return gc
	}

	// Found record is loaded into dest.
	var got user
	if e := database.FromRoute(newCtx(strconv.FormatUint(alice.ID, 10)), repo, "id", &got); e != nil {
		t.Fatalf("FromRoute found: %+v", e)
	}
	if got.ID != alice.ID || got.Name != "alice" {
		t.Fatalf("FromRoute got %+v, want alice/%d", got, alice.ID)
	}

	// Missing record -> 404 ErrNotFound.
	var missing user
	e := database.FromRoute(newCtx("999999999"), repo, "id", &missing)
	if e == nil || e.Code != axonhttp.ErrNotFound.Code || e.HTTPStatus() != http.StatusNotFound {
		t.Fatalf("missing record error = %+v", e)
	}

	// Missing route parameter -> 404.
	e = database.FromRoute(newCtx(""), repo, "id", &missing)
	if e == nil || e.Code != axonhttp.ErrNotFound.Code {
		t.Fatalf("missing param error = %+v", e)
	}

	// The route parameter is bound as a SQL value, never interpolated as a raw
	// condition: "1=1" / non-numeric ids must not load an arbitrary row.
	for _, raw := range []string{"1=1", "id", "abc", "1 OR 1=1"} {
		var leaked user
		e := database.FromRoute(newCtx(raw), repo, "id", &leaked)
		if e == nil || e.Code != axonhttp.ErrNotFound.Code {
			t.Fatalf("FromRoute(%q) = %+v (row %+v), want 404", raw, e, leaked)
		}
		if leaked.ID != 0 {
			t.Fatalf("FromRoute(%q) loaded row %+v", raw, leaked)
		}
	}

	// String primary keys (UUIDModel) resolve correctly through the same
	// parameter binding.
	if err := db.AutoMigrate(&uuidThing{}); err != nil {
		t.Fatalf("migrate uuid: %v", err)
	}
	uuidRepo := database.NewRepository[uuidThing](db)
	thing := uuidThing{Name: "thing"}
	if err := uuidRepo.Create(context.Background(), &thing); err != nil {
		t.Fatalf("Create uuidThing: %v", err)
	}
	var gotThing uuidThing
	if e := database.FromRoute(newCtx(thing.ID), uuidRepo, "id", &gotThing); e != nil || gotThing.Name != "thing" {
		t.Fatalf("FromRoute uuid = %+v / %+v", e, gotThing)
	}

	// Nil arguments fail safe with internal error rather than panicking.
	if e := database.FromRoute[user](nil, repo, "id", &missing); e == nil || e.Code != axonhttp.ErrInternal.Code {
		t.Fatalf("nil ctx error = %+v", e)
	}
	if e := database.FromRoute[user](newCtx("1"), nil, "id", &missing); e == nil || e.Code != axonhttp.ErrInternal.Code {
		t.Fatalf("nil repo error = %+v", e)
	}
	if e := database.FromRoute[user](newCtx("1"), repo, "id", nil); e == nil || e.Code != axonhttp.ErrInternal.Code {
		t.Fatalf("nil dest error = %+v", e)
	}

	// Non-not-found database error -> ErrInternal copy carrying the cause.
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close sql db: %v", err)
	}
	var fail user
	e = database.FromRoute(newCtx(strconv.FormatUint(alice.ID, 10)), repo, "id", &fail)
	if e == nil || e.Code != axonhttp.ErrInternal.Code || e.HTTPStatus() != http.StatusInternalServerError || e.Err == nil {
		t.Fatalf("db error = %+v", e)
	}
	if e == axonhttp.ErrInternal {
		t.Fatal("FromRoute must return a copy of ErrInternal, not mutate the shared sentinel")
	}
}
