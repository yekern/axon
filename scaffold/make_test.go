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
	migrationsDir := filepath.Join(dir, "database", "migrations")
	entries, err := os.ReadDir(migrationsDir)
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
		b, err := os.ReadFile(filepath.Join(migrationsDir, name))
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

func TestMakeMigrationLegacyLayout(t *testing.T) {
	dir := projectDir(t)
	legacy := filepath.Join(dir, "migrations")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Make(dir, "migration", "legacy_change", ""); err != nil {
		t.Fatalf("Make migration legacy: %v", err)
	}
	entries, err := os.ReadDir(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), "_legacy_change.sql") {
		t.Fatalf("legacy migrations dir entries = %v", entries)
	}
	if _, err := os.Stat(filepath.Join(dir, "database", "migrations")); !os.IsNotExist(err) {
		t.Fatalf("legacy project unexpectedly got database/migrations: %v", err)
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
	b, err := os.ReadFile(filepath.Join(dir, "app/middleware/auth.go"))
	if err != nil {
		t.Fatalf("middleware file missing: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"package middleware",
		`"example.com/demo/app/middleware"`,
		"func AuthMiddleware() router.MiddlewareFunc",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("middleware file missing %q:\n%s", want, got)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "app/middleware_auth.go")); !os.IsNotExist(err) {
		t.Errorf("root app/middleware_auth.go should not be used: %v", err)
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
	b, err := os.ReadFile(filepath.Join(dir, "app/providers/user.go"))
	if err != nil {
		t.Fatalf("provider file missing: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"package providers",
		`"example.com/demo/app/providers"`,
		"type UserServiceProvider struct{}",
		"func (UserServiceProvider) Register(app *axon.Application) error",
		"providerList(",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("provider file missing %q:\n%s", want, got)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "app/provider_user.go")); !os.IsNotExist(err) {
		t.Errorf("root app/provider_user.go should not be used: %v", err)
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

func TestMakeSubdirectory(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "handler", "admin/User", ""); err != nil {
		t.Fatalf("Make handler admin/User: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "internal/handlers/admin/user.go"))
	if err != nil {
		t.Fatalf("subdir handler file missing: %v", err)
	}
	got := string(b)
	for _, want := range []string{"package admin", "type UserHandler struct", "func NewUserHandler()"} {
		if !strings.Contains(got, want) {
			t.Errorf("admin/user.go missing %q:\n%s", want, got)
		}
	}
	if err := Make(dir, "handler", "admin/User", ""); err == nil {
		t.Fatal("re-running make on an existing subdir file should fail")
	}
	if err := Make(dir, "test", "admin/User", ""); err != nil {
		t.Fatalf("Make test admin/User: %v", err)
	}
	b, err = os.ReadFile(filepath.Join(dir, "internal/handlers/admin/user_test.go"))
	if err != nil {
		t.Fatalf("subdir handler test missing: %v", err)
	}
	got = string(b)
	for _, want := range []string{"package admin", "func TestUserHandlerIndex(t *testing.T)", "NewUserHandler()"} {
		if !strings.Contains(got, want) {
			t.Errorf("admin/user_test.go missing %q:\n%s", want, got)
		}
	}
	if err := Make(dir, "service", "billing/api/Invoice", ""); err != nil {
		t.Fatalf("Make service billing/api/Invoice: %v", err)
	}
	b, err = os.ReadFile(filepath.Join(dir, "internal/services/billing/api/invoice.go"))
	if err != nil {
		t.Fatalf("nested service file missing: %v", err)
	}
	got = string(b)
	for _, want := range []string{"package api", "type InvoiceService struct", "func NewInvoiceService()"} {
		if !strings.Contains(got, want) {
			t.Errorf("billing/api/invoice.go missing %q:\n%s", want, got)
		}
	}
	if err := Make(dir, "request", "billing/CreateInvoice", "due_at:time.Time"); err != nil {
		t.Fatalf("Make request billing/CreateInvoice: %v", err)
	}
	b, err = os.ReadFile(filepath.Join(dir, "internal/requests/billing/create_invoice.go"))
	if err != nil {
		t.Fatalf("subdir request file missing: %v", err)
	}
	got = string(b)
	for _, want := range []string{"package billing", `"time"`, "type CreateInvoiceRequest struct", "DueAt time.Time"} {
		if !strings.Contains(got, want) {
			t.Errorf("billing/create_invoice.go missing %q:\n%s", want, got)
		}
	}
}

func TestMakeSubdirectoryAllKinds(t *testing.T) {
	dir := projectDir(t)
	cases := []struct {
		kind, name, path, pkg string
		wants                 []string
	}{
		{"model", "billing/Invoice", "internal/models/billing/invoice.go", "billing", []string{"package billing", "type Invoice struct", "database.Model"}},
		{"repository", "billing/Invoice", "internal/repositories/billing/invoice.go", "billing", []string{"package billing", `models "example.com/demo/internal/models/billing"`, "database.Repository[models.Invoice]", "func NewInvoiceRepository(app *axon.Application)"}},
		{"handler", "billing/Invoice", "internal/handlers/billing/invoice.go", "billing", []string{"package billing", "type InvoiceHandler struct", "func NewInvoiceHandler()"}},
		{"test", "billing/Invoice", "internal/handlers/billing/invoice_test.go", "billing", []string{"package billing", "func TestInvoiceHandlerIndex(t *testing.T)", "NewInvoiceHandler()"}},
		{"service", "billing/Invoice", "internal/services/billing/invoice.go", "billing", []string{"package billing", "type InvoiceService struct", "func NewInvoiceService()"}},
		{"request", "billing/CreateInvoice", "internal/requests/billing/create_invoice.go", "billing", []string{"package billing", "type CreateInvoiceRequest struct", "func (r *CreateInvoiceRequest) Bind"}},
		{"provider", "billing/Invoice", "app/providers/billing/invoice.go", "billing", []string{"package billing", `"example.com/demo/app/providers/billing"`, "type InvoiceServiceProvider struct"}},
		{"command", "billing/Sync", "app/console/billing/sync.go", "billing", []string{"package billing", "type SyncCommand struct", "func NewSync()"}},
		{"middleware", "billing/Auth", "app/middleware/billing/auth.go", "billing", []string{"package billing", `"example.com/demo/app/middleware/billing"`, "func AuthMiddleware() router.MiddlewareFunc"}},
		{"event", "billing/OrderPaid", "internal/events/billing/order_paid.go", "billing", []string{"package billing", `events "example.com/demo/internal/events"`, `events.Register("order_paid"`}},
		{"listener", "billing/OrderPaid", "internal/listeners/billing/order_paid.go", "billing", []string{"package billing", `listeners "example.com/demo/internal/listeners"`, `listeners.Handle("order_paid"`}},
		{"job", "billing/SendMail", "internal/jobs/billing/send_mail.go", "billing", []string{"package billing", `jobs "example.com/demo/internal/jobs"`, `jobs.Register("send_mail"`}},
		{"notification", "billing/InvoicePaid", "internal/notifications/billing/invoice_paid.go", "billing", []string{"package billing", "type InvoicePaid struct"}},
		{"policy", "billing/Post", "internal/policies/billing/post.go", "billing", []string{"package billing", `policies "example.com/demo/internal/policies"`, `policies.Register("post"`}},
		{"task", "billing/Cleanup", "internal/tasks/billing/cleanup.go", "billing", []string{"package billing", `tasks "example.com/demo/internal/tasks"`, `tasks.Register(`}},
		{"factory", "billing/User", "database/factories/billing/user.go", "billing", []string{"package billing", `factories "example.com/demo/database/factories"`, `factories.Register("user"`}},
		{"seeder", "billing/User", "database/seeders/billing/user.go", "billing", []string{"package billing", `seeders "example.com/demo/database/seeders"`, `seeders.Register("user"`}},
	}
	for _, tc := range cases {
		if err := Make(dir, tc.kind, tc.name, ""); err != nil {
			t.Fatalf("Make %s %s: %v", tc.kind, tc.name, err)
		}
		b, err := os.ReadFile(filepath.Join(dir, tc.path))
		if err != nil {
			t.Fatalf("%s file %s missing: %v", tc.kind, tc.path, err)
		}
		got := string(b)
		if !strings.Contains(got, "package "+tc.pkg) {
			t.Errorf("%s file does not use package %s:\n%s", tc.kind, tc.pkg, got)
		}
		for _, want := range tc.wants {
			if !strings.Contains(got, want) {
				t.Errorf("%s file missing %q:\n%s", tc.kind, want, got)
			}
		}
	}
	// Nested paths use the final segment as package name.
	if err := Make(dir, "handler", "api/v1/Shipment", ""); err != nil {
		t.Fatalf("Make handler api/v1/Shipment: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "internal/handlers/api/v1/shipment.go"))
	if err != nil {
		t.Fatalf("nested handler file missing: %v", err)
	}
	for _, want := range []string{"package v1", "type ShipmentHandler struct"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("nested handler file missing %q:\n%s", want, b)
		}
	}
}

func TestMakeSubdirectoryValidation(t *testing.T) {
	dir := projectDir(t)
	for _, name := range []string{
		"/User", "admin/", "admin//User", "../User", "admin/../User", "Admin/User", "type/User", `admin\User`, "admin/user-name",
	} {
		if err := Make(dir, "handler", name, ""); err == nil {
			t.Errorf("Make handler accepted invalid path %q", name)
		}
	}
	if err := Make(dir, "migration", "admin/User", ""); err == nil || !strings.Contains(err.Error(), "migration") {
		t.Fatalf("Make migration admin/User err = %v, want migration subdirectory rejection", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "internal"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("invalid make calls wrote files under internal/: %v", entries)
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
