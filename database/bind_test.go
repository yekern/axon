package database_test

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/yekern/axon/database"
	axonhttp "github.com/yekern/axon/http"
)

type neutralRouteContext struct {
	context.Context
	params map[string]string
}

func (c *neutralRouteContext) Param(key string) string {
	if c == nil || c.params == nil {
		return ""
	}
	return c.params[key]
}

func newNeutralRouteContext(id string) *neutralRouteContext {
	params := map[string]string{}
	if id != "" {
		params["id"] = id
	}
	return &neutralRouteContext{Context: context.Background(), params: params}
}

func TestFromRoute(t *testing.T) {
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

	// Found record is loaded into dest.
	var got user
	if e := database.FromRoute(newNeutralRouteContext(strconv.FormatUint(alice.ID, 10)), repo, "id", &got); e != nil {
		t.Fatalf("FromRoute found: %+v", e)
	}
	if got.ID != alice.ID || got.Name != "alice" {
		t.Fatalf("FromRoute got %+v, want alice/%d", got, alice.ID)
	}

	// Missing record -> 404 ErrNotFound.
	var missing user
	e := database.FromRoute(newNeutralRouteContext("999999999"), repo, "id", &missing)
	if e == nil || e.Code != axonhttp.ErrNotFound.Code || e.HTTPStatus() != http.StatusNotFound {
		t.Fatalf("missing record error = %+v", e)
	}

	// Missing route parameter -> 404.
	e = database.FromRoute(newNeutralRouteContext(""), repo, "id", &missing)
	if e == nil || e.Code != axonhttp.ErrNotFound.Code {
		t.Fatalf("missing param error = %+v", e)
	}

	// The route parameter is bound as a SQL value, never interpolated as a raw
	// condition: "1=1" / non-numeric ids must not load an arbitrary row.
	for _, raw := range []string{"1=1", "id", "abc", "1 OR 1=1"} {
		var leaked user
		e := database.FromRoute(newNeutralRouteContext(raw), repo, "id", &leaked)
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
	if e := database.FromRoute(newNeutralRouteContext(thing.ID), uuidRepo, "id", &gotThing); e != nil || gotThing.Name != "thing" {
		t.Fatalf("FromRoute uuid = %+v / %+v", e, gotThing)
	}

	// Nil arguments fail safe with internal error rather than panicking.
	if e := database.FromRoute[user](nil, repo, "id", &missing); e == nil || e.Code != axonhttp.ErrInternal.Code {
		t.Fatalf("nil ctx error = %+v", e)
	}
	var typedNil *neutralRouteContext
	if e := database.FromRoute[user](typedNil, repo, "id", &missing); e == nil || e.Code != axonhttp.ErrInternal.Code {
		t.Fatalf("typed nil ctx error = %+v", e)
	}
	if e := database.FromRoute[user](newNeutralRouteContext("1"), nil, "id", &missing); e == nil || e.Code != axonhttp.ErrInternal.Code {
		t.Fatalf("nil repo error = %+v", e)
	}
	if e := database.FromRoute[user](newNeutralRouteContext("1"), repo, "id", nil); e == nil || e.Code != axonhttp.ErrInternal.Code {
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
	e = database.FromRoute(newNeutralRouteContext(strconv.FormatUint(alice.ID, 10)), repo, "id", &fail)
	if e == nil || e.Code != axonhttp.ErrInternal.Code || e.HTTPStatus() != http.StatusInternalServerError || e.Err == nil {
		t.Fatalf("db error = %+v", e)
	}
	if e == axonhttp.ErrInternal {
		t.Fatal("FromRoute must return a copy of ErrInternal, not mutate the shared sentinel")
	}
}

func TestBindByIDPureDataAPI(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[user](db)
	u := user{Name: "pure", Age: 20}
	if err := repo.Create(context.Background(), &u); err != nil {
		t.Fatalf("Create: %v", err)
	}
	var got user
	if err := database.BindByID(context.Background(), repo, strconv.FormatUint(u.ID, 10), &got); err != nil {
		t.Fatalf("BindByID found: %v", err)
	}
	if got.ID != u.ID || got.Name != "pure" {
		t.Fatalf("BindByID got %+v", got)
	}
	var missing user
	if err := database.BindByID(context.Background(), repo, "999999999", &missing); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("BindByID missing = %v, want gorm.ErrRecordNotFound", err)
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		repo *database.Repository[user]
		id   string
		dest *user
	}{
		{"nil_ctx", nil, repo, "1", &missing},
		{"nil_repo", context.Background(), nil, "1", &missing},
		{"nil_dest", context.Background(), repo, "1", nil},
		{"empty_id", context.Background(), repo, "", &missing},
	} {
		if err := database.BindByID(tc.ctx, tc.repo, tc.id, tc.dest); !errors.Is(err, database.ErrInvalidBind) {
			t.Fatalf("%s err = %v, want ErrInvalidBind", tc.name, err)
		}
	}
	// RouteContext is satisfied by any neutral context, not just gin.Context.
	var _ database.RouteContext = (*neutralRouteContext)(nil)
}

func TestDatabasePackageHasNoGinOrHTTPDependency(t *testing.T) {
	cmd := exec.Command("go", "list", "-f", "{{join .Imports \"\\n\"}}", ".")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list direct imports: %v\n%s", err, out)
	}
	direct := string(out)
	for _, forbidden := range []string{"github.com/gin-gonic/gin", "github.com/yekern/axon/http", "net/http"} {
		for _, line := range strings.Split(direct, "\n") {
			if strings.TrimSpace(line) == forbidden {
				t.Fatalf("database package directly imports forbidden %q:\n%s", forbidden, direct)
			}
		}
	}
	// Direct imports must stay free of gin/http; transitive dependencies such as
	// logger/gin adapters are outside the data layer boundary.
	cmd = exec.Command("go", "list", "-deps", ".")
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list deps: %v\n%s", err, out)
	}
	deps := "\n" + string(out) + "\n"
	for _, forbidden := range []string{"github.com/yekern/axon/http", "github.com/gin-gonic/gin"} {
		if strings.Contains(deps, "\n"+forbidden+"\n") {
			t.Fatalf("database dependency graph includes %s", forbidden)
		}
	}
}
