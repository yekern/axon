package database_test

import (
	"testing"

	"gorm.io/gorm"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/database"
)

// user and uuidThing are the model fixtures used across model/repository tests.
type user struct {
	database.Model
	Name string
	Age  int
}

type uuidThing struct {
	database.UUIDModel
	Name string
}

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := database.NewGorm(config.DatabaseConnection{Driver: "sqlite", Database: ":memory:"}, 0)
	if err != nil {
		t.Fatalf("NewGorm: %v", err)
	}
	return db
}

func TestModel(t *testing.T) {
	database.SetIDStrategy("snowflake")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	u := user{Name: "alice", Age: 30}
	if err := db.Create(&u).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	if u.ID == 0 {
		t.Fatal("expected generated ID")
	}
	if u.CreatedAt.IsZero() || u.UpdatedAt.IsZero() {
		t.Fatalf("timestamps not set: created=%v updated=%v", u.CreatedAt, u.UpdatedAt)
	}

	var got user
	if err := db.First(&got, u.ID).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got.Name != "alice" || got.Age != 30 {
		t.Fatalf("got %+v", got)
	}
}

func TestSnowflake(t *testing.T) {
	database.SetIDStrategy("snowflake")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	a := user{Name: "a"}
	b := user{Name: "b"}
	if err := db.Create(&a).Error; err != nil {
		t.Fatalf("create a: %v", err)
	}
	if err := db.Create(&b).Error; err != nil {
		t.Fatalf("create b: %v", err)
	}
	if a.ID == 0 || b.ID == 0 {
		t.Fatalf("expected non-zero snowflake IDs, got %d %d", a.ID, b.ID)
	}
	if a.ID == b.ID {
		t.Fatal("snowflake IDs must be distinct")
	}
	if b.ID <= a.ID {
		t.Fatalf("snowflake IDs must be monotonic: %d then %d", a.ID, b.ID)
	}
	// snowflake IDs are 64-bit epoch-based; a real one is far beyond 32 bits.
	if a.ID < 1<<32 {
		t.Fatalf("ID %d too small to be a snowflake", a.ID)
	}
}

func TestAuto(t *testing.T) {
	database.SetIDStrategy("auto")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	a := user{Name: "a"}
	b := user{Name: "b"}
	c := user{Name: "c"}
	for _, u := range []*user{&a, &b, &c} {
		if err := db.Create(u).Error; err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	if a.ID != 1 || b.ID != 2 || c.ID != 3 {
		t.Fatalf("auto-increment IDs = %d %d %d, want 1 2 3", a.ID, b.ID, c.ID)
	}
}

func TestUUIDModel(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&uuidThing{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	x := uuidThing{Name: "x"}
	if err := db.Create(&x).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	if len(x.ID) != 36 {
		t.Fatalf("UUID length = %d (%q), want 36", len(x.ID), x.ID)
	}
	var got uuidThing
	if err := db.First(&got, "id = ?", x.ID).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got.Name != "x" {
		t.Fatalf("got %+v", got)
	}

	// explicit ID is preserved
	y := uuidThing{ID: "11111111-1111-1111-1111-111111111111", Name: "y"}
	if err := db.Create(&y).Error; err != nil {
		t.Fatalf("create with explicit id: %v", err)
	}
	if y.ID != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("explicit ID overwritten: %q", y.ID)
	}
}

func TestSnowflakeNodeSwitchPreservesPerNodeIDs(t *testing.T) {
	oldStrategy := database.IDStrategy()
	oldNode := database.SnowflakeNodeID()
	t.Cleanup(func() {
		database.SetIDStrategy(oldStrategy)
		_ = database.SetNodeID(oldNode)
	})
	database.SetIDStrategy("snowflake")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatal(err)
	}
	seen := make(map[uint64]bool)
	createBatch := func(node int64, n int) []uint64 {
		t.Helper()
		if err := database.SetNodeID(node); err != nil {
			t.Fatalf("SetNodeID(%d): %v", node, err)
		}
		ids := make([]uint64, 0, n)
		for range n {
			u := user{Name: "switch"}
			if err := db.Create(&u).Error; err != nil {
				t.Fatalf("create: %v", err)
			}
			if u.ID == 0 || seen[u.ID] {
				t.Fatalf("duplicate/invalid snowflake id %d", u.ID)
			}
			seen[u.ID] = true
			ids = append(ids, u.ID)
		}
		return ids
	}
	firstA := createBatch(1, 80)
	_ = createBatch(2, 80)
	secondA := createBatch(1, 80)
	if secondA[0] <= firstA[len(firstA)-1] {
		t.Fatalf("node 1 IDs not monotonic after A->B->A switch: last=%d next=%d", firstA[len(firstA)-1], secondA[0])
	}
}

func TestSetNodeID(t *testing.T) {
	if err := database.SetNodeID(-1); err == nil {
		t.Fatal("negative node id should fail")
	}
	if err := database.SetNodeID(1024); err == nil {
		t.Fatal("node id > 1023 should fail")
	}
	t.Cleanup(func() { _ = database.SetNodeID(1) })
	if err := database.SetNodeID(7); err != nil {
		t.Fatalf("SetNodeID(7): %v", err)
	}
	database.SetIDStrategy("snowflake")
	db := newTestDB(t)
	if err := db.AutoMigrate(&user{}); err != nil {
		t.Fatal(err)
	}
	a, b := &user{Name: "a"}, &user{Name: "b"}
	if err := db.Create(a).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(b).Error; err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID {
		t.Fatalf("snowflake ids collided: %d", a.ID)
	}
	// Node 7 encodes into bits 12..21 of the snowflake id.
	if got := (a.ID >> 12) & 0x3ff; got != 7 {
		t.Fatalf("node bits = %d, want 7", got)
	}
}
