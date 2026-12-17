package database_test

import (
	"context"
	"errors"
	"testing"

	"github.com/yekern/axon/database"
)

func TestRepository(t *testing.T) {
	database.SetIDStrategy("snowflake")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[user](db)
	ctx := context.Background()

	// Create
	alice := user{Name: "alice", Age: 30}
	if err := repo.Create(ctx, &alice); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if alice.ID == 0 {
		t.Fatal("expected ID after Create")
	}
	if err := repo.Create(ctx, &user{Name: "bob", Age: 25}); err != nil {
		t.Fatalf("Create bob: %v", err)
	}

	// First / FirstByID
	var got user
	if err := repo.First(ctx, &got, "name = ?", "alice"); err != nil {
		t.Fatalf("First: %v", err)
	}
	if got.Age != 30 {
		t.Fatalf("First got %+v", got)
	}
	var byID user
	if err := repo.FirstByID(ctx, alice.ID, &byID); err != nil {
		t.Fatalf("FirstByID: %v", err)
	}
	if byID.Name != "alice" {
		t.Fatalf("FirstByID got %+v", byID)
	}

	// Find / Count
	var all []user
	if err := repo.Find(ctx, &all); err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("Find len = %d, want 2", len(all))
	}
	n, err := repo.Count(ctx, "age >= ?", 25)
	if err != nil || n != 2 {
		t.Fatalf("Count = %d, %v; want 2", n, err)
	}

	// Update
	alice.Age = 31
	if err := repo.Update(ctx, &alice); err != nil {
		t.Fatalf("Update: %v", err)
	}
	var reloaded user
	if err := repo.FirstByID(ctx, alice.ID, &reloaded); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Age != 31 {
		t.Fatalf("after Update age = %d, want 31", reloaded.Age)
	}

	// Delete (soft)
	if err := repo.Delete(ctx, &alice); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}

func TestList(t *testing.T) {
	database.SetIDStrategy("auto")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[user](db)
	ctx := context.Background()

	for _, u := range []user{
		{Name: "alice", Age: 30},
		{Name: "bob", Age: 25},
		{Name: "alicia", Age: 28},
		{Name: "carol", Age: 40},
	} {
		if err := repo.Create(ctx, &u); err != nil {
			t.Fatalf("create: %v", err)
		}
	}

	// pagination: page 1 size 2, order by age desc
	res, err := repo.List(ctx, database.Query{Page: 1, PageSize: 2, Order: "age desc"})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if res.Total != 4 {
		t.Fatalf("Total = %d, want 4", res.Total)
	}
	if len(res.Items) != 2 {
		t.Fatalf("len = %d, want 2", len(res.Items))
	}
	if res.Items[0].Age != 40 || res.Items[1].Age != 30 {
		t.Fatalf("order desc ages = %d %d, want 40 30", res.Items[0].Age, res.Items[1].Age)
	}

	// page 2
	res2, err := repo.List(ctx, database.Query{Page: 2, PageSize: 2, Order: "age desc"})
	if err != nil {
		t.Fatalf("List page2: %v", err)
	}
	if len(res2.Items) != 2 || res2.Items[0].Age != 28 || res2.Items[1].Age != 25 {
		t.Fatalf("page2 ages = %+v", res2.Items)
	}

	// Where equal filter
	res3, err := repo.List(ctx, database.Query{Where: map[string]any{"age": 30}})
	if err != nil {
		t.Fatalf("List where: %v", err)
	}
	if res3.Total != 1 || res3.Items[0].Name != "alice" {
		t.Fatalf("where age=30 → %+v", res3.Items)
	}

	// Like filter (name LIKE %ali%)
	res4, err := repo.List(ctx, database.Query{Like: map[string]string{"name": "ali"}})
	if err != nil {
		t.Fatalf("List like: %v", err)
	}
	if res4.Total != 2 { // alice + alicia
		t.Fatalf("like %%ali%% → total %d, want 2", res4.Total)
	}

	// default page size (empty items is non-nil)
	res5, err := repo.List(ctx, database.Query{})
	if err != nil {
		t.Fatalf("List default: %v", err)
	}
	if res5.Page != 1 || res5.PageSize != 20 {
		t.Fatalf("defaults = page %d size %d", res5.Page, res5.PageSize)
	}
	if res5.Items == nil {
		t.Fatal("Items should be non-nil empty slice")
	}
}

func TestSoftDelete(t *testing.T) {
	database.SetIDStrategy("auto")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[user](db)
	ctx := context.Background()

	u := user{Name: "soft", Age: 1}
	if err := repo.Create(ctx, &u); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := repo.Delete(ctx, &u); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	// Find no longer returns it
	var out []user
	if err := repo.Find(ctx, &out); err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("soft-deleted still visible via Find: %+v", out)
	}

	// Unscoped sees it
	var unscoped []user
	if err := repo.DB().Unscoped().Find(&unscoped).Error; err != nil {
		t.Fatalf("Unscoped Find: %v", err)
	}
	if len(unscoped) != 1 {
		t.Fatalf("Unscoped len = %d, want 1", len(unscoped))
	}

	// List WithTrashed includes it
	res, err := repo.List(ctx, database.Query{WithTrashed: true})
	if err != nil {
		t.Fatalf("List WithTrashed: %v", err)
	}
	if res.Total != 1 {
		t.Fatalf("WithTrashed total = %d, want 1", res.Total)
	}

	// Restore brings it back
	if err := repo.Restore(ctx, u.ID); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	var got user
	if err := repo.FirstByID(ctx, u.ID, &got); err != nil {
		t.Fatalf("FirstByID after Restore: %v", err)
	}
	if got.Name != "soft" {
		t.Fatalf("restored = %+v", got)
	}

	// ForceDelete binds the id as a parameter: a non-numeric string must not be
	// interpreted as a raw SQL condition (which would delete every row).
	other := user{Name: "keep"}
	if err := repo.Create(ctx, &other); err != nil {
		t.Fatalf("create other: %v", err)
	}
	if err := repo.ForceDelete(ctx, "id=id"); err != nil {
		t.Fatalf("ForceDelete injection probe: %v", err)
	}
	var kept []user
	if err := repo.DB().Unscoped().Find(&kept).Error; err != nil {
		t.Fatalf("list after injection probe: %v", err)
	}
	if len(kept) != 2 {
		t.Fatalf("ForceDelete(non-numeric) deleted rows: %d remain, want 2", len(kept))
	}
	if err := repo.ForceDelete(ctx, other.ID); err != nil {
		t.Fatalf("ForceDelete other: %v", err)
	}
	if err := repo.ForceDelete(ctx, u.ID); err != nil {
		t.Fatalf("ForceDelete: %v", err)
	}
	var after []user
	if err := repo.DB().Unscoped().Find(&after).Error; err != nil {
		t.Fatalf("Unscoped after ForceDelete: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("ForceDelete left %d rows", len(after))
	}
}

func TestTransaction(t *testing.T) {
	database.SetIDStrategy("auto")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[user](db)
	ctx := context.Background()

	// rollback path: fn returns error → nothing persisted
	boom := errors.New("boom")
	err := repo.Transaction(ctx, func(txCtx context.Context) error {
		// The SAME repo, called with the transaction ctx, automatically uses
		// the transaction — no tx-bound Repository needed.
		if err := repo.Create(txCtx, &user{Name: "tx-rollback", Age: 1}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Transaction err = %v, want boom", err)
	}
	n, _ := repo.Count(ctx)
	if n != 0 {
		t.Fatalf("rollback left %d rows", n)
	}

	// commit path
	if err := repo.Transaction(ctx, func(txCtx context.Context) error {
		return repo.Create(txCtx, &user{Name: "tx-commit", Age: 2})
	}); err != nil {
		t.Fatalf("Transaction commit: %v", err)
	}
	n, _ = repo.Count(ctx)
	if n != 1 {
		t.Fatalf("commit count = %d, want 1", n)
	}
}

// TestNestedTransaction verifies an inner Transaction reuses the outer
// transaction as a savepoint (not a second connection): if the outer returns
// an error, the inner's committed writes roll back too.
func TestNestedTransaction(t *testing.T) {
	database.SetIDStrategy("auto")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[user](db)
	ctx := context.Background()

	err := repo.Transaction(ctx, func(outerCtx context.Context) error {
		if err := repo.Create(outerCtx, &user{Name: "outer", Age: 1}); err != nil {
			return err
		}
		// Inner transaction on the SAME ctx: must reuse the outer tx.
		if err := repo.Transaction(outerCtx, func(innerCtx context.Context) error {
			return repo.Create(innerCtx, &user{Name: "inner", Age: 2})
		}); err != nil {
			return err
		}
		return errors.New("outer rollback")
	})
	if err == nil {
		t.Fatal("expected outer transaction error")
	}
	n, _ := repo.Count(ctx)
	if n != 0 {
		t.Fatalf("nested rollback left %d rows, want 0 (inner must be rolled back)", n)
	}
}

// TestNestedTransactionInnerErrorOuterCommit verifies an inner error rolls back
// only to the savepoint, leaving the outer transaction free to commit its own
// writes.
func TestNestedTransactionInnerErrorOuterCommit(t *testing.T) {
	database.SetIDStrategy("auto")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[user](db)
	ctx := context.Background()

	innerErr := errors.New("inner boom")
	err := repo.Transaction(ctx, func(outerCtx context.Context) error {
		if err := repo.Create(outerCtx, &user{Name: "outer", Age: 1}); err != nil {
			return err
		}
		// Inner transaction returns an error → rolls back to the savepoint only.
		if err := repo.Transaction(outerCtx, func(innerCtx context.Context) error {
			if err := repo.Create(innerCtx, &user{Name: "inner", Age: 2}); err != nil {
				return err
			}
			return innerErr
		}); !errors.Is(err, innerErr) {
			return err
		}
		return nil // outer continues and commits
	})
	if err != nil {
		t.Fatalf("outer commit: %v", err)
	}
	// outer persists; inner rolled back by the savepoint.
	n, _ := repo.Count(ctx)
	if n != 1 {
		t.Fatalf("count = %d, want 1 (outer only, inner rolled back)", n)
	}
}
