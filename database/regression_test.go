package database_test

import (
	"context"
	"testing"

	"github.com/yekern/axon/database"
)

func TestListRejectsUnsafeIdentifiers(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := database.NewRepository[user](db)
	ctx := context.Background()

	bad := []database.Query{
		{Where: map[string]any{"age = 1 OR 1=1": 1}},
		{Like: map[string]string{"name; DROP TABLE user": "a"}},
		{Order: "age; DROP TABLE user"},
		{Order: "age DESC, (SELECT 1)"},
		{Preload: []string{"Users;DROP"}},
	}
	for i, q := range bad {
		if _, err := repo.List(ctx, q); err == nil {
			t.Fatalf("case %d: unsafe query accepted: %+v", i, q)
		}
	}

	// Legitimate identifier/order forms remain accepted.
	valid := []database.Query{
		{Where: map[string]any{"age": 1}, Order: "age desc, id asc"},
		{Like: map[string]string{"name": "a"}},
	}
	for i, q := range valid {
		if _, err := repo.List(ctx, q); err != nil {
			t.Fatalf("case %d: valid query rejected: %v", i, err)
		}
	}
}
