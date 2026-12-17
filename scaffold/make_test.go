package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNaming(t *testing.T) {
	cases := []struct{ in, snake, pascal string }{
		{"User", "user", "User"},
		{"UserOrder", "user_order", "UserOrder"},
		{"user_order", "user_order", "UserOrder"},
		{"user", "user", "User"},
		{"HTTPServer", "http_server", "HTTPServer"},
		{"userID", "user_id", "UserID"},
	}
	for _, c := range cases {
		if got := toSnake(c.in); got != c.snake {
			t.Errorf("toSnake(%q) = %q, want %q", c.in, got, c.snake)
		}
		if got := toPascal(c.in); got != c.pascal {
			t.Errorf("toPascal(%q) = %q, want %q", c.in, got, c.pascal)
		}
	}
}

func projectDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/demo\n\ngo 1.27.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// scaffold layout markers (DetectProject checks app/ + internal/)
	for _, d := range []string{"app", "internal"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestMakeModel(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "model", "User", "name:string age:int"); err != nil {
		t.Fatalf("Make model: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "internal/models/user.go"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{
		"package models",
		"type User struct",
		"database.Model",
		"Name string `gorm:\"column:name\" json:\"name\"`",
		"Age  int    `gorm:\"column:age\" json:\"age\"`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("user.go missing %q:\n%s", want, got)
		}
	}
}

func TestMakeFactory(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "factory", "User", ""); err != nil {
		t.Fatalf("Make factory: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "database/factories/user.go"))
	if err != nil {
		t.Fatalf("factory file missing: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"package factories",
		"factory.Define(\"user\"",
		"*gofakeit.Faker",
		"f.Name()",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("user.go missing %q:\n%s", want, got)
		}
	}
}

func TestMakeSeeder(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "seeder", "User", ""); err != nil {
		t.Fatalf("Make seeder: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "database/seeders/user.go"))
	if err != nil {
		t.Fatalf("seeder file missing: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"package seeders",
		"type UserSeeder struct{}",
		"func (s *UserSeeder) Run(ctx context.Context) error",
		"seed.Register(\"user\", &UserSeeder{})",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("user.go missing %q:\n%s", want, got)
		}
	}
}

func TestMakeMigration(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "migration", "create_users", ""); err != nil {
		t.Fatalf("Make migration: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 migration files, got %d", len(entries))
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), "_create_users.up.sql") && !strings.HasSuffix(e.Name(), "_create_users.down.sql") {
			t.Errorf("unexpected migration file %q", e.Name())
		}
	}
}

func TestMakeNonProjectDir(t *testing.T) {
	dir := t.TempDir() // no go.mod
	if err := Make(dir, "model", "User", ""); err == nil {
		t.Fatal("expected error in non-project directory")
	}
}

func TestParseFields(t *testing.T) {
	fields, err := ParseFields("name:string age:int")
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 2 || fields[0].Name != "Name" || fields[0].Column != "name" || fields[1].Name != "Age" || fields[1].Column != "age" {
		t.Fatalf("ParseFields = %+v", fields)
	}
	if _, err := ParseFields("name"); err == nil {
		t.Fatal("expected error for malformed field")
	}
}
