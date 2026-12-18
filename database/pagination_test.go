package database_test

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/yekern/axon/database"
)

func seedCursorUsers(t *testing.T) (*database.Repository[user], context.Context) {
	t.Helper()
	database.SetIDStrategy("auto")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[user](db)
	ctx := context.Background()
	rows := []user{
		{Model: database.Model{ID: 1, CreatedAt: time.Date(2024, 1, 1, 0, 0, 1, 0, time.UTC)}, Name: "alice", Age: 20},
		{Model: database.Model{ID: 2, CreatedAt: time.Date(2024, 1, 1, 0, 0, 2, 0, time.UTC)}, Name: "bob", Age: 20},
		{Model: database.Model{ID: 3, CreatedAt: time.Date(2024, 1, 1, 0, 0, 3, 0, time.UTC)}, Name: "carol", Age: 10},
		{Model: database.Model{ID: 4, CreatedAt: time.Date(2024, 1, 1, 0, 0, 4, 0, time.UTC)}, Name: "dave", Age: 20},
		{Model: database.Model{ID: 5, CreatedAt: time.Date(2024, 1, 1, 0, 0, 5, 0, time.UTC)}, Name: "erin", Age: 30},
	}
	for i := range rows {
		if err := repo.Create(ctx, &rows[i]); err != nil {
			t.Fatalf("create %d: %v", rows[i].ID, err)
		}
	}
	return repo, ctx
}

func TestListCursorDefaultOrderAndPagination(t *testing.T) {
	repo, ctx := seedCursorUsers(t)

	page1, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2})
	if err != nil {
		t.Fatalf("page1: %v", err)
	}
	if page1.Limit != 2 || !page1.HasMore || page1.NextCursor == "" || page1.Total != nil {
		t.Fatalf("page1 meta = %+v", page1)
	}
	if len(page1.Items) != 2 || page1.Items[0].ID != 5 || page1.Items[1].ID != 4 {
		t.Fatalf("page1 ids = %+v", idsOf(page1.Items))
	}

	page2, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Cursor: page1.NextCursor, IncludeTotal: true})
	if err != nil {
		t.Fatalf("page2: %v", err)
	}
	if !page2.HasMore || page2.NextCursor == "" || page2.Total == nil || *page2.Total != 5 {
		t.Fatalf("page2 meta = %+v", page2)
	}
	if len(page2.Items) != 2 || page2.Items[0].ID != 3 || page2.Items[1].ID != 2 {
		t.Fatalf("page2 ids = %+v", idsOf(page2.Items))
	}

	page3, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Cursor: page2.NextCursor})
	if err != nil {
		t.Fatalf("page3: %v", err)
	}
	if page3.HasMore || page3.NextCursor != "" || len(page3.Items) != 1 || page3.Items[0].ID != 1 {
		t.Fatalf("page3 = %+v ids=%v", page3, idsOf(page3.Items))
	}

	// Default limit and max cap match the page paginator.
	def, err := repo.ListCursor(ctx, database.CursorQuery{})
	if err != nil || def.Limit != database.DefaultPageSize {
		t.Fatalf("default limit = %d, %v", def.Limit, err)
	}
	capped, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 1000})
	if err != nil || capped.Limit != database.MaxPageSize || len(capped.Items) != 5 {
		t.Fatalf("capped limit = %d len=%d, %v", capped.Limit, len(capped.Items), err)
	}
}

func TestListCursorOrderTieBreakerAndAllRows(t *testing.T) {
	repo, ctx := seedCursorUsers(t)

	// age DESC with automatic id DESC tie-breaker:
	// (30,5) (20,4) (20,2) (20,1) (10,3)
	var got []uint64
	cursor := ""
	for {
		res, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Cursor: cursor, Order: "age DESC"})
		if err != nil {
			t.Fatalf("ListCursor(age DESC): %v", err)
		}
		for _, u := range res.Items {
			got = append(got, u.ID)
		}
		if !res.HasMore {
			if res.NextCursor != "" {
				t.Fatal("last page returned NextCursor")
			}
			break
		}
		cursor = res.NextCursor
	}
	want := []uint64{5, 4, 2, 1, 3}
	if len(got) != len(want) {
		t.Fatalf("collected ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("collected ids = %v, want %v", got, want)
		}
	}

	// ASC order appends an ASC tie-breaker: (10,3) (20,1) (20,2) (20,4) (30,5).
	asc, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 10, Order: "age ASC"})
	if err != nil {
		t.Fatalf("ListCursor(age ASC): %v", err)
	}
	wantAsc := []uint64{3, 1, 2, 4, 5}
	if asc.HasMore || len(asc.Items) != len(wantAsc) {
		t.Fatalf("ASC page = %+v ids=%v", asc, idsOf(asc.Items))
	}
	for i, u := range asc.Items {
		if u.ID != wantAsc[i] {
			t.Fatalf("ASC ids = %v, want %v", idsOf(asc.Items), wantAsc)
		}
	}

	// Mixed directions use the OR-of-AND keyset expansion:
	// age DESC, id ASC -> (30,5) (20,1) (20,2) (20,4) (10,3).
	var mixed []uint64
	cursor = ""
	for {
		res, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Cursor: cursor, Order: "age DESC, id ASC"})
		if err != nil {
			t.Fatalf("ListCursor(mixed): %v", err)
		}
		for _, u := range res.Items {
			mixed = append(mixed, u.ID)
		}
		if !res.HasMore {
			break
		}
		cursor = res.NextCursor
	}
	wantMixed := []uint64{5, 1, 2, 4, 3}
	if len(mixed) != len(wantMixed) {
		t.Fatalf("mixed ids = %v, want %v", mixed, wantMixed)
	}
	for i := range wantMixed {
		if mixed[i] != wantMixed[i] {
			t.Fatalf("mixed ids = %v, want %v", mixed, wantMixed)
		}
	}

	// created_at is time.Time; cursor encodes/decodes it losslessly.
	times, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Order: "created_at DESC"})
	if err != nil {
		t.Fatalf("ListCursor(created_at): %v", err)
	}
	if len(times.Items) != 2 || times.Items[0].ID != 5 || times.Items[1].ID != 4 || !times.HasMore {
		t.Fatalf("created_at page = %+v ids=%v", times, idsOf(times.Items))
	}
	next, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Order: "created_at DESC", Cursor: times.NextCursor})
	if err != nil || len(next.Items) != 2 || next.Items[0].ID != 3 || next.Items[1].ID != 2 {
		t.Fatalf("created_at next page = %+v ids=%v err=%v", next, idsOf(next.Items), err)
	}
}

func TestListCursorFiltersAndSoftDelete(t *testing.T) {
	repo, ctx := seedCursorUsers(t)

	// Filter + cursor + IncludeTotal (total is the full filtered set).
	res, err := repo.ListCursor(ctx, database.CursorQuery{
		Limit: 1, Order: "age DESC", Where: map[string]any{"age": 20}, IncludeTotal: true,
	})
	if err != nil || *res.Total != 3 || res.Items[0].ID != 4 {
		t.Fatalf("filter page1 = %+v ids=%v err=%v", res, idsOf(res.Items), err)
	}
	res2, err := repo.ListCursor(ctx, database.CursorQuery{
		Limit: 1, Cursor: res.NextCursor, Order: "age DESC", Where: map[string]any{"age": 20}, IncludeTotal: true,
	})
	if err != nil || *res2.Total != 3 || res2.Items[0].ID != 2 {
		t.Fatalf("filter page2 = %+v ids=%v err=%v", res2, idsOf(res2.Items), err)
	}
	like, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 10, Like: map[string]string{"name": "ali"}})
	if err != nil || len(like.Items) != 1 || like.Items[0].Name != "alice" {
		t.Fatalf("like page = %+v err=%v", like, err)
	}

	// Soft-deleted rows are excluded by default and included with WithTrashed.
	victim := user{}
	if err := repo.FirstByID(ctx, 1, &victim); err != nil {
		t.Fatalf("reload victim: %v", err)
	}
	if err := repo.Delete(ctx, &victim); err != nil {
		t.Fatalf("delete: %v", err)
	}
	visible, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 10})
	if err != nil || len(visible.Items) != 4 {
		t.Fatalf("cursor default after delete len=%d err=%v", len(visible.Items), err)
	}
	all, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 10, WithTrashed: true})
	if err != nil || len(all.Items) != 5 {
		t.Fatalf("cursor WithTrashed len=%d err=%v", len(all.Items), err)
	}
}

func TestListCursorFilterSignatureBinding(t *testing.T) {
	repo, ctx := seedCursorUsers(t)

	page1, err := repo.ListCursor(ctx, database.CursorQuery{
		Limit: 1, Order: "age DESC", Where: map[string]any{"age": 20},
	})
	if err != nil || page1.Items[0].ID != 4 || !page1.HasMore {
		t.Fatalf("filter page1 = %+v err=%v", page1, err)
	}
	// Same filter (including an equivalent numeric type) continues normally.
	page2, err := repo.ListCursor(ctx, database.CursorQuery{
		Limit: 1, Cursor: page1.NextCursor, Order: "age DESC", Where: map[string]any{"age": int64(20)},
	})
	if err != nil || page2.Items[0].ID != 2 || !page2.HasMore {
		t.Fatalf("filter page2 = %+v err=%v", page2, err)
	}

	for name, q := range map[string]database.CursorQuery{
		"where changed": {
			Limit: 1, Cursor: page1.NextCursor, Order: "age DESC", Where: map[string]any{"age": 10},
		},
		"where removed": {
			Limit: 1, Cursor: page1.NextCursor, Order: "age DESC",
		},
		"like added": {
			Limit: 1, Cursor: page1.NextCursor, Order: "age DESC",
			Where: map[string]any{"age": 20}, Like: map[string]string{"name": "a"},
		},
	} {
		if _, err := repo.ListCursor(ctx, q); err == nil ||
			!strings.Contains(err.Error(), "invalid cursor") ||
			!strings.Contains(err.Error(), "filter mismatch") {
			t.Fatalf("%s error = %v, want invalid cursor filter mismatch", name, err)
		}
	}

	like1, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 1, Like: map[string]string{"name": "a"}})
	if err != nil || like1.Items[0].ID != 4 || !like1.HasMore {
		t.Fatalf("like page1 = %+v err=%v", like1, err)
	}
	like2, err := repo.ListCursor(ctx, database.CursorQuery{
		Limit: 1, Cursor: like1.NextCursor, Like: map[string]string{"name": "a"},
	})
	if err != nil || like2.Items[0].ID != 3 {
		t.Fatalf("like page2 = %+v err=%v", like2, err)
	}
	if _, err := repo.ListCursor(ctx, database.CursorQuery{
		Limit: 1, Cursor: like1.NextCursor, Like: map[string]string{"name": "e"},
	}); err == nil || !strings.Contains(err.Error(), "filter mismatch") {
		t.Fatalf("like mismatch error = %v", err)
	}

	base, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 1})
	if err != nil || !base.HasMore {
		t.Fatalf("base page = %+v err=%v", base, err)
	}
	if _, err := repo.ListCursor(ctx, database.CursorQuery{
		Limit: 1, Cursor: base.NextCursor, WithTrashed: true,
	}); err == nil || !strings.Contains(err.Error(), "filter mismatch") {
		t.Fatalf("with_trashed mismatch error = %v", err)
	}

	// Map key order is normalized, so equivalent multi-key filters match.
	for _, row := range []user{
		{Model: database.Model{ID: 6}, Name: "same", Age: 40},
		{Model: database.Model{ID: 7}, Name: "same", Age: 40},
	} {
		if err := repo.Create(ctx, &row); err != nil {
			t.Fatalf("create %d: %v", row.ID, err)
		}
	}
	multi1, err := repo.ListCursor(ctx, database.CursorQuery{
		Limit: 1, Where: map[string]any{"name": "same", "age": 40},
	})
	if err != nil || multi1.Items[0].ID != 7 || !multi1.HasMore {
		t.Fatalf("multi-key page1 = %+v err=%v", multi1, err)
	}
	multi2, err := repo.ListCursor(ctx, database.CursorQuery{
		Limit: 1, Cursor: multi1.NextCursor, Where: map[string]any{"age": 40, "name": "same"},
	})
	if err != nil || multi2.Items[0].ID != 6 || multi2.HasMore {
		t.Fatalf("multi-key page2 = %+v err=%v", multi2, err)
	}

	// Legacy v1 tokens and v2 tokens without a filter signature are rejected.
	v1 := base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"o":"id desc","a":[{"k":"uint","v":"7"}]}`))
	if _, err := repo.ListCursor(ctx, database.CursorQuery{Cursor: v1}); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("legacy v1 cursor error = %v", err)
	}
	noFilter := base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"o":"id desc","a":[{"k":"uint","v":"7"}]}`))
	if _, err := repo.ListCursor(ctx, database.CursorQuery{Cursor: noFilter}); err == nil || !strings.Contains(err.Error(), "missing filter signature") {
		t.Fatalf("missing filter signature error = %v", err)
	}
}

func TestListCursorUUIDPrimaryKey(t *testing.T) {
	database.SetIDStrategy("auto")
	db := newTestDB(t)
	if err := db.AutoMigrate(&uuidThing{}); err != nil {
		t.Fatalf("migrate uuidThing: %v", err)
	}
	repo := database.NewRepository[uuidThing](db)
	ctx := context.Background()
	for _, row := range []uuidThing{
		{UUIDModel: database.UUIDModel{ID: "a"}, Name: "a"},
		{UUIDModel: database.UUIDModel{ID: "c"}, Name: "c"},
		{UUIDModel: database.UUIDModel{ID: "b"}, Name: "b"},
	} {
		if err := repo.Create(ctx, &row); err != nil {
			t.Fatalf("create uuid: %v", err)
		}
	}
	page1, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2})
	if err != nil || len(page1.Items) != 2 || page1.Items[0].ID != "c" || page1.Items[1].ID != "b" || !page1.HasMore {
		t.Fatalf("uuid page1 = %+v err=%v", page1, err)
	}
	page2, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Cursor: page1.NextCursor})
	if err != nil || len(page2.Items) != 1 || page2.Items[0].ID != "a" || page2.HasMore {
		t.Fatalf("uuid page2 = %+v err=%v", page2, err)
	}
}

func TestListCursorErrorsAndValidation(t *testing.T) {
	repo, ctx := seedCursorUsers(t)

	page, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Order: "age DESC"})
	if err != nil {
		t.Fatalf("initial page: %v", err)
	}
	if _, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Order: "age ASC", Cursor: page.NextCursor}); err == nil || !strings.Contains(err.Error(), "order mismatch") {
		t.Fatalf("order mismatch error = %v", err)
	}
	for _, bad := range []string{"not-base64!", "e30", "eyJ2IjoyfQ"} {
		if _, err := repo.ListCursor(ctx, database.CursorQuery{Cursor: bad}); err == nil {
			t.Fatalf("invalid cursor %q accepted", bad)
		}
	}
	for _, badOrder := range []string{"age; DROP TABLE users", "missing_col DESC", "age DESC NULLS LAST", "age DESC, age ASC"} {
		if _, err := repo.ListCursor(ctx, database.CursorQuery{Order: badOrder}); err == nil {
			t.Fatalf("invalid cursor order %q accepted", badOrder)
		}
	}
	if _, err := repo.ListCursor(ctx, database.CursorQuery{Where: map[string]any{"age = 1 OR 1=1": 1}}); err == nil {
		t.Fatal("unsafe where column accepted")
	}
}

type cursorNullable struct {
	database.Model
	Score *int
}

type cursorKeyword struct {
	database.Model
	Group string
}

func TestListCursorSQLKeywordColumn(t *testing.T) {
	database.SetIDStrategy("auto")
	db := newTestDB(t)
	if err := db.AutoMigrate(&cursorKeyword{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[cursorKeyword](db)
	ctx := context.Background()
	for _, row := range []cursorKeyword{
		{Model: database.Model{ID: 1}, Group: "b"},
		{Model: database.Model{ID: 2}, Group: "a"},
		{Model: database.Model{ID: 3}, Group: "c"},
	} {
		if err := repo.Create(ctx, &row); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	page1, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Order: "group DESC"})
	if err != nil {
		t.Fatalf("keyword order page1: %v", err)
	}
	if len(page1.Items) != 2 || page1.Items[0].ID != 3 || page1.Items[1].ID != 1 || !page1.HasMore {
		t.Fatalf("keyword order page1 = %+v", page1)
	}
	page2, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Order: "group DESC", Cursor: page1.NextCursor})
	if err != nil || len(page2.Items) != 1 || page2.Items[0].ID != 2 || page2.HasMore {
		t.Fatalf("keyword order page2 = %+v, %v", page2, err)
	}
}

func TestListSQLKeywordColumn(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&cursorKeyword{}); err != nil {
		t.Fatal(err)
	}
	repo := database.NewRepository[cursorKeyword](db)
	ctx := context.Background()
	for _, row := range []cursorKeyword{
		{Model: database.Model{ID: 1}, Group: "b"},
		{Model: database.Model{ID: 2}, Group: "a"},
		{Model: database.Model{ID: 3}, Group: "c"},
	} {
		r := row
		if err := repo.Create(ctx, &r); err != nil {
			t.Fatal(err)
		}
	}
	res, err := repo.List(ctx, database.Query{
		Where: map[string]any{"group": "a"},
		Like:  map[string]string{"group": "a"},
		Order: "group DESC",
	})
	if err != nil {
		t.Fatalf("List keyword column: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Group != "a" {
		t.Fatalf("List keyword result = %+v", res.Items)
	}
	if _, err := repo.ListCursor(ctx, database.CursorQuery{
		Limit: 10,
		Where: map[string]any{"group": "b"},
		Order: "group DESC",
	}); err != nil {
		t.Fatalf("ListCursor keyword filter: %v", err)
	}
}

func TestListCursorSQLiteNonUTCTimestamps(t *testing.T) {
	database.SetIDStrategy("auto")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[user](db)
	ctx := context.Background()
	loc := time.FixedZone("UTC+8", 8*3600)
	for i := 1; i <= 4; i++ {
		row := user{
			Model: database.Model{
				ID:        uint64(i),
				CreatedAt: time.Date(2024, 1, 1, 8, 0, i, 0, loc),
			},
			Name: "u",
			Age:  i,
		}
		if err := repo.Create(ctx, &row); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	var got []uint64
	cursor := ""
	for {
		res, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Cursor: cursor, Order: "created_at DESC"})
		if err != nil {
			t.Fatalf("non-UTC time cursor: %v", err)
		}
		for _, u := range res.Items {
			got = append(got, u.ID)
		}
		if !res.HasMore {
			break
		}
		cursor = res.NextCursor
	}
	want := []uint64{4, 3, 2, 1}
	if len(got) != len(want) {
		t.Fatalf("non-UTC ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("non-UTC ids = %v, want %v", got, want)
		}
	}
}

func TestListCursorRejectsNullSortValue(t *testing.T) {
	database.SetIDStrategy("auto")
	db := newTestDB(t)
	if err := db.AutoMigrate(&cursorNullable{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[cursorNullable](db)
	ctx := context.Background()
	one := 1
	rows := []cursorNullable{
		{Model: database.Model{ID: 1}, Score: nil},
		{Model: database.Model{ID: 2}, Score: nil},
		{Model: database.Model{ID: 3}, Score: &one},
	}
	for i := range rows {
		if err := repo.Create(ctx, &rows[i]); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	// SQLite DESC puts non-NULL first and NULL last; with limit 2 the second
	// row is NULL while a third row exists, so a cursor cannot be constructed.
	if _, err := repo.ListCursor(ctx, database.CursorQuery{Limit: 2, Order: "score DESC"}); err == nil || !strings.Contains(err.Error(), "NULL") {
		t.Fatalf("null sort value error = %v", err)
	}
	// A NULL row after the first page's boundary must not be silently skipped:
	// score=2,1,NULL with limit=1 emits a page boundary at 2, but a later NULL
	// would be excluded by ordinary keyset comparisons.
	score2, score1 := 2, 1
	db2 := newTestDB(t)
	if err := db2.AutoMigrate(&cursorNullable{}); err != nil {
		t.Fatalf("migrate db2: %v", err)
	}
	repo2 := database.NewRepository[cursorNullable](db2)
	for _, row := range []cursorNullable{
		{Model: database.Model{ID: 1}, Score: nil},
		{Model: database.Model{ID: 2}, Score: &score1},
		{Model: database.Model{ID: 3}, Score: &score2},
	} {
		if err := repo2.Create(ctx, &row); err != nil {
			t.Fatalf("create db2: %v", err)
		}
	}
	if _, err := repo2.ListCursor(ctx, database.CursorQuery{Limit: 1, Order: "score DESC"}); err == nil || !strings.Contains(err.Error(), "NULL") {
		t.Fatalf("later NULL sort value error = %v", err)
	}
}

func TestListClampsPageSize(t *testing.T) {
	repo, ctx := seedCursorUsers(t)
	res, err := repo.List(ctx, database.Query{PageSize: 1000})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if res.PageSize != database.MaxPageSize {
		t.Fatalf("PageSize = %d, want %d", res.PageSize, database.MaxPageSize)
	}
}

func idsOf(items []user) []uint64 {
	out := make([]uint64, len(items))
	for i, item := range items {
		out[i] = item.ID
	}
	return out
}
