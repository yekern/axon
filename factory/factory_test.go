package factory_test

import (
	"testing"

	"github.com/brianvoe/gofakeit/v7"
	"gorm.io/gorm"

	"github.com/yekern/axon/factory"
	"github.com/yekern/axon/testutil"
)

type testUser struct {
	ID    uint `gorm:"primaryKey"`
	Name  string
	Email string `gorm:"uniqueIndex"`
	Role  string
	Age   int
}

type otherUser struct {
	ID uint `gorm:"primaryKey"`
}

type hookedUser struct {
	ID     uint `gorm:"primaryKey"`
	Name   string
	Email  string `gorm:"uniqueIndex"`
	Hooked string
}

func (u *hookedUser) BeforeCreate(*gorm.DB) error {
	if u.Hooked == "" {
		u.Hooked = "hooked"
	}
	return nil
}

func defineUser(name string) *factory.Definition[testUser] {
	d := factory.Define(name, func(f *gofakeit.Faker) testUser {
		return testUser{Name: f.Name(), Email: f.Email(), Role: "user", Age: 18}
	})
	d.State("admin", func(u testUser) testUser {
		u.Role = "admin"
		return u
	})
	d.State("adult", func(u testUser) testUser {
		u.Age = 21
		return u
	})
	return d
}

func assertPanics(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	fn()
}

func TestDefine(t *testing.T) {
	const name = "t28_define"
	d := defineUser(name)
	if d == nil {
		t.Fatal("Define returned nil")
	}
	u := factory.Make[testUser](name, factory.WithSeed(1))
	if u.Name == "" || u.Email == "" {
		t.Fatalf("built user empty: %+v", u)
	}

	// Redefining the same name replaces the definition.
	factory.Define(name, func(*gofakeit.Faker) testUser { return testUser{Name: "fixed", Email: "fixed@example.com"} })
	if got := factory.Make[testUser](name); got.Name != "fixed" {
		t.Fatalf("redefined Make = %+v", got)
	}

	assertPanics(t, func() { factory.Define[testUser]("", nil) })
	assertPanics(t, func() { factory.Define[testUser]("t28_nil_build", nil) })
	assertPanics(t, func() { factory.Make[testUser]("t28_missing_definition") })
	assertPanics(t, func() { factory.Make[otherUser](name) }) // type mismatch
}

func TestMake(t *testing.T) {
	const name = "t28_make"
	defineUser(name)
	u := factory.Make[testUser](name)
	if u.Name == "" || u.Email == "" || u.Role != "user" || u.Age != 18 {
		t.Fatalf("Make = %+v", u)
	}
	u2 := factory.Make[testUser](name, factory.WithState("admin"))
	if u2.Role != "admin" {
		t.Fatalf("Make admin = %+v", u2)
	}
}

func TestSeed(t *testing.T) {
	const name = "t28_seed"
	defineUser(name)
	a := factory.Make[testUser](name, factory.WithSeed(12345))
	b := factory.Make[testUser](name, factory.WithSeed(12345))
	if a != b {
		t.Fatalf("same seed produced different values:\n%+v\n%+v", a, b)
	}
	c := factory.Make[testUser](name, factory.WithSeed(54321))
	if a == c {
		t.Fatalf("different seeds produced identical value: %+v", a)
	}

	// Seed 0 must be deterministic too (gofakeit.New(0) would use crypto rand).
	z1 := factory.Make[testUser](name, factory.WithSeed(0))
	z2 := factory.Make[testUser](name, factory.WithSeed(0))
	if z1 != z2 {
		t.Fatalf("seed 0 not deterministic:\n%+v\n%+v", z1, z2)
	}
	db1 := testutil.TestDB(t, testutil.WithModels(&testUser{}))
	db2 := testutil.TestDB(t, testutil.WithModels(&testUser{}))
	seq1 := factory.Count[testUser](name, 2, db1, factory.WithSeed(0))
	seq2 := factory.Count[testUser](name, 2, db2, factory.WithSeed(0))
	for i := range seq1 {
		if seq1[i].Name != seq2[i].Name || seq1[i].Email != seq2[i].Email {
			t.Fatalf("seed 0 Count sequence differs at %d: %+v vs %+v", i, seq1[i], seq2[i])
		}
	}
}

func TestOverride(t *testing.T) {
	const name = "t28_override"
	defineUser(name)
	got := factory.Make[testUser](name,
		factory.WithState("admin"),
		factory.WithOverrides(func(u testUser) testUser {
			u.Role = "override-1"
			return u
		}),
		factory.WithOverrides(func(u testUser) testUser {
			u.Name = "overridden"
			return u
		}),
	)
	if got.Role != "override-1" || got.Name != "overridden" {
		t.Fatalf("overrides = %+v", got)
	}
	assertPanics(t, func() {
		factory.Make[testUser](name, factory.WithOverrides(func(s string) string { return s }))
	})
}

func TestCreate(t *testing.T) {
	const name = "t28_create"
	defineUser(name)
	db := testutil.TestDB(t, testutil.WithModels(&testUser{}))
	u := factory.Create[testUser](name, db, factory.WithSeed(7), factory.WithState("admin"))
	if u.ID == 0 || u.Role != "admin" {
		t.Fatalf("Create = %+v", u)
	}
	var count int64
	if err := db.Model(&testUser{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("count after Create = %d, %v", count, err)
	}
	var loaded testUser
	if err := db.First(&loaded, u.ID).Error; err != nil || loaded.Email != u.Email {
		t.Fatalf("loaded = %+v, %v", loaded, err)
	}

	assertPanics(t, func() { factory.Create[testUser](name, nil) })
	// Same seed produces the same unique email -> DB unique constraint failure panics.
	assertPanics(t, func() { factory.Create[testUser](name, db, factory.WithSeed(7)) })

	// Pointer-receiver GORM hook must run and return updated fields.
	const hookName = "t28_create_hooked"
	factory.Define(hookName, func(f *gofakeit.Faker) hookedUser {
		return hookedUser{Name: f.Name(), Email: f.Email()}
	})
	hdb := testutil.TestDB(t, testutil.WithModels(&hookedUser{}))
	hu := factory.Create[hookedUser](hookName, hdb, factory.WithSeed(11))
	if hu.ID == 0 || hu.Hooked != "hooked" {
		t.Fatalf("hooked Create = %+v", hu)
	}
	var loadedHook hookedUser
	if err := hdb.First(&loadedHook, hu.ID).Error; err != nil || loadedHook.Hooked != "hooked" {
		t.Fatalf("loaded hooked = %+v, %v", loadedHook, err)
	}

	// Pointer-typed definitions persist the pointer itself (not **T).
	const ptrName = "t28_create_ptr"
	factory.Define(ptrName, func(f *gofakeit.Faker) *hookedUser {
		return &hookedUser{Name: f.Name(), Email: f.Email()}
	})
	ph := factory.Create[*hookedUser](ptrName, hdb, factory.WithSeed(12))
	if ph == nil || ph.ID == 0 || ph.Hooked != "hooked" {
		t.Fatalf("pointer Create = %+v", ph)
	}
}

func TestCount(t *testing.T) {
	const name = "t28_count"
	defineUser(name)
	db := testutil.TestDB(t, testutil.WithModels(&testUser{}))
	users := factory.Count[testUser](name, 4, db, factory.WithSeed(99))
	if len(users) != 4 {
		t.Fatalf("Count len = %d", len(users))
	}
	seenEmail := map[string]bool{}
	for i, u := range users {
		if u.ID == 0 {
			t.Fatalf("user %d not persisted: %+v", i, u)
		}
		if seenEmail[u.Email] {
			t.Fatalf("duplicate email in Count: %q", u.Email)
		}
		seenEmail[u.Email] = true
	}
	var dbCount int64
	if err := db.Model(&testUser{}).Count(&dbCount).Error; err != nil || dbCount != 4 {
		t.Fatalf("db count = %d, %v", dbCount, err)
	}

	// Same seed reproduces the same sequence (ignoring generated IDs).
	db2 := testutil.TestDB(t, testutil.WithModels(&testUser{}))
	users2 := factory.Count[testUser](name, 4, db2, factory.WithSeed(99))
	for i := range users {
		if users[i].Name != users2[i].Name || users[i].Email != users2[i].Email || users[i].Age != users2[i].Age {
			t.Fatalf("seed sequence differs at %d: %+v vs %+v", i, users[i], users2[i])
		}
	}

	// n <= 0 returns an empty slice without needing a DB.
	if got := factory.Count[testUser](name, 0, (*gorm.DB)(nil)); len(got) != 0 {
		t.Fatalf("Count(0) = %v", got)
	}
	assertPanics(t, func() { factory.Count[testUser](name, 2, nil) })
}

func TestState(t *testing.T) {
	const name = "t28_state"
	d := defineUser(name)
	if d.State("replaced", func(u testUser) testUser { u.Age = 30; return u }) == nil {
		t.Fatal("State should be chainable")
	}
	got := factory.Make[testUser](name, factory.WithState("admin"), factory.WithState("adult"))
	if got.Role != "admin" || got.Age != 21 {
		t.Fatalf("two states = %+v", got)
	}
	// Replacing a state overrides the previous implementation.
	factory.Make[testUser](name, factory.WithState("replaced"))
	d.State("replaced", func(u testUser) testUser { u.Age = 40; return u })
	if got := factory.Make[testUser](name, factory.WithState("replaced")); got.Age != 40 {
		t.Fatalf("replaced state age = %d, want 40", got.Age)
	}
	assertPanics(t, func() { factory.Make[testUser](name, factory.WithState("missing")) })
	assertPanics(t, func() { d.State("", nil) })
}
