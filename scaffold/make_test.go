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
		`register("user"`,
		`factory.DefineIn(r, "user"`,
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
		`register("user", func(*axon.Application) seed.Seeder`,
		"return &UserSeeder{}",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("user.go missing %q:\n%s", want, got)
		}
	}
}

func TestMakeMigration(t *testing.T) {
	dir := projectDir(t)
	// Two back-to-back calls must not overwrite or share a goose version.
	if err := Make(dir, "migration", "create_users", ""); err != nil {
		t.Fatalf("Make migration 1: %v", err)
	}
	if err := Make(dir, "migration", "create_users", ""); err != nil {
		t.Fatalf("Make migration 2: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 goose migration files, got %d", len(entries))
	}
	versions := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, "_create_users.sql") {
			t.Fatalf("unexpected migration file %q", name)
		}
		prefix, _, ok := strings.Cut(name, "_")
		if !ok || prefix == "" {
			t.Fatalf("migration name missing numeric version: %q", name)
		}
		for _, r := range prefix {
			if r < '0' || r > '9' {
				t.Fatalf("migration version %q is not numeric", prefix)
			}
		}
		if versions[prefix] {
			t.Fatalf("duplicate migration version %q", prefix)
		}
		versions[prefix] = true
		b, err := os.ReadFile(filepath.Join(dir, "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		got := string(b)
		for _, want := range []string{"-- +goose Up", "-- +goose Down", "CreateUsers"} {
			if !strings.Contains(got, want) {
				t.Errorf("migration missing %q:\n%s", want, got)
			}
		}
	}
}

func TestMakeCommand(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "command", "Backup", ""); err != nil {
		t.Fatalf("Make command: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "app/console/backup.go"))
	if err != nil {
		t.Fatalf("command file missing: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"package console",
		"func NewBackup() *BackupCommand",
		"Register(root *cobra.Command, boot func() (*axon.Application, error)) error",
		"boot()",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("command file missing %q:\n%s", want, got)
		}
	}
}

func TestMakeMiddleware(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "middleware", "Auth", ""); err != nil {
		t.Fatalf("Make middleware: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "app/middleware_auth.go"))
	if err != nil {
		t.Fatalf("middleware file missing: %v", err)
	}
	got := string(b)
	for _, want := range []string{"package app", "func AuthMiddleware() router.MiddlewareFunc"} {
		if !strings.Contains(got, want) {
			t.Errorf("middleware file missing %q:\n%s", want, got)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "app/middleware/auth.go")); !os.IsNotExist(err) {
		t.Errorf("old app/middleware/ target should not be used: %v", err)
	}
}

func TestMakeEventRequest(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "event", "OrderPaid", "order_id:string paid_at:time.Time"); err != nil {
		t.Fatalf("Make event: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "internal/events/order_paid.go"))
	if err != nil {
		t.Fatalf("event file missing: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"package events", `"time"`, "type OrderPaid struct", "OrderId string", `json:"order_id"`,
		"func (*OrderPaid) Name() string { return \"order_paid\" }", `Register("order_paid"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("event file missing %q:\n%s", want, got)
		}
	}
	if err := Make(dir, "request", "CreateUser", "name:string created_at:time.Time"); err != nil {
		t.Fatalf("Make request: %v", err)
	}
	b, err = os.ReadFile(filepath.Join(dir, "internal/requests/create_user.go"))
	if err != nil {
		t.Fatalf("request file missing: %v", err)
	}
	got = string(b)
	for _, want := range []string{
		"package requests", `"time"`, "type CreateUserRequest struct", "CreatedAt time.Time", `validate:"required"`,
		"func (r *CreateUserRequest) Bind(c *router.Context) bool", "BindAndValidate(r)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("request file missing %q:\n%s", want, got)
		}
	}
}

func TestMakeRepositoryAndTest(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "repository", "Post", ""); err != nil {
		t.Fatalf("Make repository: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "internal/repositories/post.go"))
	if err != nil {
		t.Fatalf("repository file missing: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"package repositories",
		`"example.com/demo/internal/models"`,
		"type PostRepository struct",
		"database.Repository[models.Post]",
		"func NewPostRepository(app *axon.Application) *PostRepository",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("repository file missing %q:\n%s", want, got)
		}
	}
	if err := Make(dir, "handler", "Backup", ""); err != nil {
		t.Fatalf("Make handler: %v", err)
	}
	if err := Make(dir, "test", "Backup", ""); err != nil {
		t.Fatalf("Make test: %v", err)
	}
	b, err = os.ReadFile(filepath.Join(dir, "internal/handlers/backup_test.go"))
	if err != nil {
		t.Fatalf("test file missing: %v", err)
	}
	got = string(b)
	for _, want := range []string{
		"package handlers",
		"func TestBackupHandlerIndex(t *testing.T)",
		"testutil.NewApp(t)",
		"NewBackupHandler()",
		`app.GET("/").Do().AssertStatus(http.StatusOK).AssertCode(0)`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("handler test missing %q:\n%s", want, got)
		}
	}
	kinds := strings.Join(Kinds(), ",")
	for _, want := range []string{"repository", "test"} {
		if !strings.Contains(kinds, want) {
			t.Errorf("Kinds() missing %q: %s", want, kinds)
		}
	}
}

func TestMakeEventingGenerators(t *testing.T) {
	dir := projectDir(t)
	cases := []struct {
		kind, name, path string
		wants            []string
	}{
		{"listener", "OrderPaid", "internal/listeners/order_paid.go", []string{"package listeners", `Handle("order_paid"`, "func HandleOrderPaid(ctx context.Context, e event.Event) error"}},
		{"notification", "Welcome", "internal/notifications/welcome.go", []string{"package notifications", "type Welcome struct", "var _ notification.Notification = (*Welcome)(nil)", "func (n *Welcome) Channels() []string"}},
		{"policy", "Post", "internal/policies/post.go", []string{"package policies", "type PostPolicy struct", "func (p *PostPolicy) Authorize(id *support.Identity, action string, resource any) bool", `register("post"`}},
		{"job", "SendMail", "internal/jobs/send_mail.go", []string{"package jobs", "type SendMailJob struct", "func (j *SendMailJob) Handle(ctx context.Context, msg *queue.Message) error", `Register("send_mail"`}},
		{"task", "Cleanup", "internal/tasks/cleanup.go", []string{"package tasks", `s.Add("@every 1h", "cleanup"`, "func(ctx context.Context) error"}},
	}
	for _, tc := range cases {
		if err := Make(dir, tc.kind, tc.name, ""); err != nil {
			t.Fatalf("Make %s: %v", tc.kind, err)
		}
		b, err := os.ReadFile(filepath.Join(dir, tc.path))
		if err != nil {
			t.Fatalf("%s file missing: %v", tc.kind, err)
		}
		got := string(b)
		for _, want := range tc.wants {
			if !strings.Contains(got, want) {
				t.Errorf("%s file missing %q:\n%s", tc.kind, want, got)
			}
		}
	}
}

func TestMakePolicyCanonicalResourceKey(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "policy", "UserProfile", ""); err != nil {
		t.Fatalf("Make policy UserProfile: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "internal/policies/user_profile.go"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{
		"package policies",
		"type UserProfilePolicy struct",
		"func (p *UserProfilePolicy) Authorize(id *support.Identity, action string, resource any) bool",
		`register("userprofile", &UserProfilePolicy{})`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("policy file missing %q:\n%s", want, got)
		}
	}
	if err := Make(dir, "policy", "UserProfile", ""); err == nil {
		t.Fatal("duplicate make policy should refuse to overwrite existing file")
	}
	for input, want := range map[string]string{
		"UserProfile":  "userprofile",
		"user_profile": "userprofile",
		"user-profile": "userprofile",
		"Post":         "post",
	} {
		if got := canonicalResourceKey(input); got != want {
			t.Errorf("canonicalResourceKey(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestMakeProvider(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "provider", "User", ""); err != nil {
		t.Fatalf("Make provider: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "app/provider_user.go"))
	if err != nil {
		t.Fatalf("provider file missing: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"package app",
		"type UserServiceProvider struct{}",
		"func (UserServiceProvider) Register(app *axon.Application) error",
		"providerList(",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("provider file missing %q:\n%s", want, got)
		}
	}
}

func TestMakeModelTimeImport(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "model", "Event", "title:string published_at:time.Time"); err != nil {
		t.Fatalf("Make model time.Time: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "internal/models/event.go"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{`"time"`, "PublishedAt time.Time"} {
		if !strings.Contains(got, want) {
			t.Fatalf("event.go missing %q:\n%s", want, got)
		}
	}
	// Unsupported package-qualified types fail before writing.
	if err := Make(dir, "model", "Bad", "when:other.Type"); err == nil {
		t.Fatal("unsupported field package should error")
	}
	if _, err := os.Stat(filepath.Join(dir, "internal/models/bad.go")); !os.IsNotExist(err) {
		t.Fatalf("failed model generation left a file behind: %v", err)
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
