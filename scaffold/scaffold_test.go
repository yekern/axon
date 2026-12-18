package scaffold

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/yekern/axon/config"
)

func clearTestEnv(t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		key := key
		old, ok := os.LookupEnv(key)
		t.Cleanup(func() {
			if ok {
				_ = os.Setenv(key, old)
			} else {
				_ = os.Unsetenv(key)
			}
		})
		_ = os.Unsetenv(key)
	}
}

func TestGeneratedConfigProductionLogPreset(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	if err := Generate(dir, "example.com/demo", ""); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	t.Chdir(dir)
	clearTestEnv(t, "APP_ENV", "AXON_APP_ENV", "LOG_FORMAT", "AXON_LOG_FORMAT", "LOG_OUTPUT", "AXON_LOG_OUTPUT")
	t.Setenv("AXON_APP_ENV", "production")
	cfg, err := config.Load("config.toml")
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.ApplyProductionLogPreset()
	if cfg.Log.Format != "json" || cfg.Log.Output != "file" {
		t.Fatalf("production log preset = %q/%q, want json/file", cfg.Log.Format, cfg.Log.Output)
	}
}

func TestGeneratedConfigShortEnvPlaceholders(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	if err := Generate(dir, "example.com/demo", ""); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	t.Chdir(dir)
	clearTestEnv(t,
		"APP_NAME", "APP_ENV", "APP_KEY", "APP_URL",
		"SERVER_HOST", "SERVER_PORT", "SERVER_TRUSTED_PROXIES",
		"DB_DRIVER", "DB_DATABASE", "DB_HOST", "DB_PORT", "DB_USERNAME", "DB_PASSWORD", "DB_LOG_LEVEL",
		"REDIS_ADDR", "JWT_SECRET", "JWT_ALGO", "LOG_FILE_DAILY", "CORS_ALLOWED_ORIGINS",
		"AXON_APP_NAME", "AXON_APP_ENV", "AXON_APP_KEY", "AXON_APP_URL",
		"AXON_SERVER_HOST", "AXON_SERVER_PORT", "AXON_SERVER_TRUSTED_PROXIES",
		"AXON_DATABASE_CONNECTIONS_MAIN_DRIVER", "AXON_DATABASE_CONNECTIONS_MAIN_DATABASE",
		"AXON_DATABASE_CONNECTIONS_MAIN_HOST", "AXON_DATABASE_CONNECTIONS_MAIN_PORT",
		"AXON_DATABASE_CONNECTIONS_MAIN_USERNAME", "AXON_DATABASE_CONNECTIONS_MAIN_PASSWORD",
		"AXON_DATABASE_CONNECTIONS_MAIN_LOG_LEVEL",
		"AXON_REDIS_ADDR", "AXON_JWT_GUARDS_DEFAULT_SECRET", "AXON_JWT_GUARDS_DEFAULT_ALGO",
		"AXON_LOG_FILE_DAILY", "AXON_CORS_ALLOWED_ORIGINS",
	)
	defaults, err := config.Load("config.toml")
	if err != nil {
		t.Fatalf("config.Load defaults: %v", err)
	}
	if defaults.App.Name != "demo" || defaults.App.Env != "local" || defaults.Server.Port != 8080 {
		t.Fatalf("generated defaults = app=%+v server=%+v", defaults.App, defaults.Server)
	}
	if !strings.HasPrefix(defaults.App.Key, "base64:") {
		t.Fatalf("generated app.key = %q, want generated .env base64 key", defaults.App.Key)
	}
	conn := defaults.Database.Connections["main"]
	if conn.Driver != "sqlite" || conn.Database != "storage/app.db" || conn.Port != 0 || conn.LogLevel != "" {
		t.Fatalf("generated database defaults = %+v", conn)
	}
	if defaults.JWT.Guards["default"].Secret == "" || defaults.JWT.Guards["default"].Algo != "HS256" {
		t.Fatalf("generated jwt defaults = %+v", defaults.JWT.Guards)
	}
	wantOrigins := []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}
	if len(defaults.Server.TrustedProxies) != len(wantOrigins) {
		t.Fatalf("trusted_proxies = %v", defaults.Server.TrustedProxies)
	}
	for i, want := range wantOrigins {
		if defaults.Server.TrustedProxies[i] != want {
			t.Fatalf("trusted_proxies = %v, want %v", defaults.Server.TrustedProxies, wantOrigins)
		}
	}

	t.Setenv("APP_ENV", "dev")
	t.Setenv("SERVER_PORT", "9999")
	t.Setenv("DB_DRIVER", "mysql")
	t.Setenv("DB_HOST", "db.internal")
	t.Setenv("DB_PORT", "3307")
	t.Setenv("DB_LOG_LEVEL", "info")
	t.Setenv("LOG_GORM_LEVEL", "debug")
	t.Setenv("REDIS_ADDR", "127.0.0.1:6380")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://a.com,https://b.com")
	t.Setenv("LOG_FILE_DAILY", "false")
	cfg, err := config.Load("config.toml")
	if err != nil {
		t.Fatalf("config.Load overrides: %v", err)
	}
	if cfg.App.Env != "dev" || cfg.Server.Port != 9999 {
		t.Fatalf("app.env/server.port = %q/%d", cfg.App.Env, cfg.Server.Port)
	}
	if cfg.Log.GormLevel != "debug" {
		t.Fatalf("log.gorm_level = %q, want debug", cfg.Log.GormLevel)
	}
	conn = cfg.Database.Connections["main"]
	if conn.Driver != "mysql" || conn.Host != "db.internal" || conn.Port != 3307 || conn.Database != "storage/app.db" || conn.LogLevel != "info" {
		t.Fatalf("database connection = %+v", conn)
	}
	if cfg.Redis.Addr != "127.0.0.1:6380" {
		t.Fatalf("redis.addr = %q", cfg.Redis.Addr)
	}
	if len(cfg.Cors.AllowedOrigins) != 2 || cfg.Cors.AllowedOrigins[0] != "https://a.com" || cfg.Cors.AllowedOrigins[1] != "https://b.com" {
		t.Fatalf("cors.allowed_origins = %v", cfg.Cors.AllowedOrigins)
	}
	if cfg.Log.File.Daily {
		t.Fatal("log.file.daily = true, want false")
	}
}

func assertGeneratedGitignore(t *testing.T, dir string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		t.Fatalf("read generated .gitignore: %v", err)
	}
	content := string(b)
	for _, want := range []string{"/dist/", "/storage/", ".env", "!.env.example", "*.exe", "*.test", ".idea/", ".DS_Store"} {
		if !strings.Contains(content, want) {
			t.Errorf("generated .gitignore missing %q:\n%s", want, content)
		}
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return
	}
	if out, err := exec.Command(git, "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	for _, ignored := range []string{
		".env", ".env.local", "storage/app.db", "storage/logs/app.log",
		"dist/demo", "bin/demo", "demo.exe", "demo.test", "coverage.out",
		".idea/workspace.xml", ".vscode/settings.json", ".DS_Store", "go.work",
	} {
		if err := exec.Command(git, "-C", dir, "check-ignore", "-q", "--no-index", ignored).Run(); err != nil {
			t.Errorf("generated .gitignore should ignore %q", ignored)
		}
	}
	for _, kept := range []string{".env.example", "main.go", "config.toml", ".axon.json"} {
		if err := exec.Command(git, "-C", dir, "check-ignore", "-q", "--no-index", kept).Run(); err == nil {
			t.Errorf("generated .gitignore should not ignore %q", kept)
		}
	}
}

func TestDirName(t *testing.T) {
	if got := DirName("example.com/demo"); got != "demo" {
		t.Fatalf("DirName = %q, want demo", got)
	}
	if got := DirName("example.com/a/b/c"); got != "c" {
		t.Fatalf("DirName = %q, want c", got)
	}
}

func TestFrameworkDependencyResolution(t *testing.T) {
	oldVersion := FrameworkVersion
	t.Cleanup(func() { FrameworkVersion = oldVersion })

	FrameworkVersion = "v9.9.9"
	dir := filepath.Join(t.TempDir(), "release")
	if err := Generate(dir, "example.com/release", ""); err != nil {
		t.Fatalf("Generate release: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	gomod := string(b)
	if !strings.Contains(gomod, "github.com/yekern/axon v9.9.9") {
		t.Fatalf("release go.mod missing pinned version:\n%s", gomod)
	}
	if strings.Contains(gomod, "replace github.com/yekern/axon") {
		t.Fatalf("release go.mod unexpectedly contains replace:\n%s", gomod)
	}
	readmeBytes, err := os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readmeBytes), "使用已发布的框架版本 v9.9.9") {
		t.Fatalf("release README missing version guidance:\n%s", readmeBytes)
	}

	FrameworkVersion = ""
	version, replace, err := resolveFramework()
	if err != nil {
		t.Fatalf("resolveFramework: %v", err)
	}
	if version == "" {
		t.Fatal("resolved framework version is empty")
	}
	if replace == "" {
		return // test binary built from a published release version
	}
	if info, err := os.Stat(filepath.Join(replace, "go.mod")); err != nil || info.IsDir() {
		t.Fatalf("local framework replace %q has no go.mod: %v", replace, err)
	}
	dir2 := filepath.Join(t.TempDir(), "local")
	if err := Generate(dir2, "example.com/local", ""); err != nil {
		t.Fatalf("Generate local: %v", err)
	}
	b, err = os.ReadFile(filepath.Join(dir2, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	gomod = string(b)
	wantReplace := "replace github.com/yekern/axon => " + goModPath(replace)
	if !strings.Contains(gomod, "github.com/yekern/axon "+version) || !strings.Contains(gomod, wantReplace) {
		t.Fatalf("local go.mod missing dependency/replace:\nwant version %q and %q\ngot:\n%s", version, wantReplace, gomod)
	}
	readmeBytes, err = os.ReadFile(filepath.Join(dir2, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readmeBytes), "本机开发模式") || !strings.Contains(string(readmeBytes), replace) {
		t.Fatalf("local README missing replace guidance:\n%s", readmeBytes)
	}
}

func TestGenerate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	if err := Generate(dir, "example.com/demo", ""); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	for _, p := range []string{
		"go.mod", ".axon.json", "main.go", "config.toml", ".env.example", ".gitignore", "README.md", "AGENTS.md",
		"config/config.go", "config/payment.go",
		"app/providers.go", "app/providers/app.go", "app/providers/routes.go",
		"app/providers/events.go", "app/providers/cron.go",
		"app/middleware.go", "app/configure.go",
		"app/console/hello.go", "app/console/token.go", "app/console/worker.go",
		"app/routes/routes.go", "app/routes/web.go", "app/routes/api.go", "app/routes/ws.go",
		"internal/handlers/home.go", "internal/handlers/ping.go", "internal/handlers/auth.go",
		"internal/models/post.go", "internal/repositories/post.go",
		"internal/services/greeter.go",
		"internal/events/registry.go", "internal/events/user_registered.go",
		"internal/listeners/registry.go", "internal/listeners/user_registered.go",
		"internal/jobs/registry.go", "internal/jobs/demo.go",
		"internal/notifications/welcome.go",
		"internal/policies/policies.go", "internal/requests/echo.go", "internal/requests/ping.go",
		"internal/tasks/registry.go",
		"examples/auth.go", "examples/cache.go", "examples/crypto.go",
		"examples/notification.go", "examples/queue_event.go", "examples/cron.go",
		"examples/storage_http.go", "examples/captcha_ws.go", "examples/validation.go",
		"examples/database.go", "examples/mail_sms.go", "examples/i18n.go",
		"examples/utils.go",
		"public/robots.txt", "locales/zh.toml", "locales/en.toml",
		"database/factories", "database/seeders", "internal/models", "internal/notifications",
		"database/factories/factories.go", "database/factories/post.go", "database/seeders/seeders.go", "database/seeders/post.go",
		"database/migrations", "database/migrations/00001_create_posts.sql", "views", "views/home.html", "views/prefs.html",
	} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "migrations")); !os.IsNotExist(err) {
		t.Errorf("top-level migrations/ should not be generated: %v", err)
	}
	assertGeneratedGitignore(t, dir)

	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	gomod := string(b)
	for _, want := range []string{"module example.com/demo", "gofakeit", "github.com/yekern/axon"} {
		if !strings.Contains(gomod, want) {
			t.Errorf("go.mod missing %q:\n%s", want, gomod)
		}
	}
	if strings.Contains(gomod, "duke-git/lancet") {
		t.Errorf("go.mod should not depend on lancet:\n%s", gomod)
	}

	// main.go imports the generated module's app package and config sections.
	b, _ = os.ReadFile(filepath.Join(dir, "main.go"))
	if !strings.Contains(string(b), `"example.com/demo/app"`) || !strings.Contains(string(b), `appconfig "example.com/demo/config"`) || !strings.Contains(string(b), "ConfigSections: appconfig.Sections()") {
		t.Errorf("main.go missing module/config sections import: %s", b)
	}
	if !strings.Contains(string(b), `var version = "0.1.0"`) || !strings.Contains(string(b), "Version:        version") {
		t.Errorf("main.go missing injectable version variable: %s", b)
	}
	// Service providers are split by concern under app/providers and aggregated
	// in app/providers.go.
	for _, old := range []string{"app/provider_app.go", "app/provider_routes.go", "app/provider_events.go", "app/provider_cron.go"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(old))); !os.IsNotExist(err) {
			t.Errorf("old root provider file %s should not be generated: %v", old, err)
		}
	}
	var providers strings.Builder
	for _, p := range []string{
		"app/providers.go", "app/providers/app.go", "app/providers/routes.go",
		"app/providers/events.go", "app/providers/cron.go",
	} {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		providers.Write(b)
	}
	providerSrc := providers.String()
	for _, want := range []string{
		`type ServiceProvider interface`,
		`appproviders "example.com/demo/app/providers"`,
		`appproviders.AppServiceProvider{}`,
		`appproviders.RouteServiceProvider{Middleware: Middleware}`,
		`appproviders.EventServiceProvider{}`,
		`appproviders.CronServiceProvider{}`,
		`providerList(`,
		`appconsole "example.com/demo/app/console"`,
		`package providers`,
		`appconsole.NewHello()`,
		`appconsole.NewToken()`,
		`appconsole.NewWorker()`,
		`approutes "example.com/demo/app/routes"`,
		`appevents "example.com/demo/internal/events"`,
		`applisteners "example.com/demo/internal/listeners"`,
		`appfactories "example.com/demo/database/factories"`,
		`appseeders "example.com/demo/database/seeders"`,
		`apppolicies "example.com/demo/internal/policies"`,
		`appfactories.Bind(app)`,
		`appseeders.Bind(app)`,
		`apppolicies.Bind(app)`,
		`apptasks "example.com/demo/internal/tasks"`,
		`approutes.Register(r)`,
		`appevents.Bind(d)`,
		`applisteners.Bind(d)`,
		`apptasks.Apply(app.Cron())`,
	} {
		if !strings.Contains(providerSrc, want) {
			t.Errorf("app providers missing %q:\n%s", want, providerSrc)
		}
	}
	providersFile, err := os.ReadFile(filepath.Join(dir, "app/providers.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		`_ "example.com/demo/internal/policies"`,
		`_ "example.com/demo/database/factories"`,
	} {
		if strings.Contains(string(providersFile), forbidden) {
			t.Errorf("app/providers.go still uses blank import %q:\n%s", forbidden, providersFile)
		}
	}
	providerAppFile, err := os.ReadFile(filepath.Join(dir, "app/providers/app.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(providerAppFile), "appseeders.DB") || strings.Contains(string(providerAppFile), "app.DB()") {
		t.Errorf("providers/app.go should inject app scope through seeders.Bind:\n%s", providerAppFile)
	}

	// Routes are split into a package with web/api files; the old single file is gone.
	if _, err := os.Stat(filepath.Join(dir, "app/routes.go")); !os.IsNotExist(err) {
		t.Errorf("old single-file app/routes.go should not be generated: %v", err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "app/routes/routes.go"))
	if !strings.Contains(string(b), "registerWeb(r)") || !strings.Contains(string(b), "registerAPI(r)") || !strings.Contains(string(b), "registerWS(r)") {
		t.Errorf("routes.go missing group registration:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "app/routes/api.go"))
	for _, want := range []string{`api.GET("/ping", ping.Ping)`, `protected := api.Group("").Auth()`, `protected.GET("/me", auth.Me)`, `api.POST("/echo", ping.Echo).NoCSRF()`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("api.go missing starter route %q:\n%s", want, b)
		}
	}
	b, _ = os.ReadFile(filepath.Join(dir, "app/routes/ws.go"))
	for _, want := range []string{`r.Upgrade("/ws"`, `}).Auth().Name("ws.connect")`, "conn.Identity()"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("ws.go missing %q:\n%s", want, b)
		}
	}
	// Starter auth handler + token command + protected route example.
	b, _ = os.ReadFile(filepath.Join(dir, "internal/handlers/auth.go"))
	if !strings.Contains(string(b), "func (h *AuthHandler) Me") || !strings.Contains(string(b), "c.Identity()") {
		t.Errorf("auth handler missing identity usage:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "app/console/token.go"))
	for _, want := range []string{"func NewToken()", "token:issue <user-id>", "app.JWT().Default().Sign", `app.Env() == "production" && !force`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("token command missing %q:\n%s", want, b)
		}
	}
	// Starter DB chain: model + repository + migration + factory + seeder.
	b, _ = os.ReadFile(filepath.Join(dir, "internal/models/post.go"))
	if !strings.Contains(string(b), "type Post struct") || !strings.Contains(string(b), "database.Model") {
		t.Errorf("starter model missing:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "internal/repositories/post.go"))
	for _, want := range []string{"type PostRepository struct", "database.Repository[models.Post]", "func NewPostRepository(app *axon.Application)"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("starter repository missing %q:\n%s", want, b)
		}
	}
	b, _ = os.ReadFile(filepath.Join(dir, "database/factories/post.go"))
	if !strings.Contains(string(b), `register("posts"`) || !strings.Contains(string(b), `factory.DefineIn(r, "posts"`) || !strings.Contains(string(b), "models.Post") {
		t.Errorf("starter post factory missing scoped registration:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "database/seeders/post.go"))
	if !strings.Contains(string(b), `register("posts"`) || !strings.Contains(string(b), "factory.CountIn[models.Post]") || !strings.Contains(string(b), "NewPostSeeder(app *axon.Application)") {
		t.Errorf("starter post seeder missing scoped registration:\n%s", b)
	}
	for _, p := range []string{
		"database/factories/factories.go", "database/factories/post.go",
		"database/seeders/seeders.go", "database/seeders/post.go",
		"internal/policies/policies.go",
	} {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if strings.Contains(string(b), "func init()") {
			t.Errorf("%s must not use init() registration:\n%s", p, b)
		}
	}
	b, _ = os.ReadFile(filepath.Join(dir, "database/factories/factories.go"))
	if !strings.Contains(string(b), "func Bind(app *axon.Application)") || !strings.Contains(string(b), "app.Factories()") {
		t.Errorf("factory registry missing scoped Bind:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "database/seeders/seeders.go"))
	if !strings.Contains(string(b), "func Bind(app *axon.Application)") || !strings.Contains(string(b), "app.Seeders().Register") {
		t.Errorf("seeder registry missing scoped Bind:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "internal/policies/policies.go"))
	if !strings.Contains(string(b), "func Bind(app *axon.Application)") || !strings.Contains(string(b), "app.RegisterPolicy") {
		t.Errorf("policy registry missing scoped Bind:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "database/migrations/00001_create_posts.sql"))
	if !strings.Contains(string(b), "-- +goose Up") || !strings.Contains(string(b), "CREATE TABLE post (") {
		t.Errorf("starter migration missing:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "app/routes/web.go"))
	if !strings.Contains(string(b), `handlers.NewHomeHandler()`) || !strings.Contains(string(b), `r.GET("/", home.Index)`) ||
		!strings.Contains(string(b), `r.GET("/prefs", home.Prefs)`) || !strings.Contains(string(b), `r.POST("/prefs", home.SavePrefs)`) {
		t.Errorf("web.go missing starter routes:\n%s", b)
	}

	// Starter console command registers on the root command with lazy boot.
	b, _ = os.ReadFile(filepath.Join(dir, "app/console/hello.go"))
	consoleCmd := string(b)
	for _, want := range []string{"package console", "func NewHello()", "Register(root *cobra.Command, boot func() (*axon.Application, error)) error", "boot()"} {
		if !strings.Contains(consoleCmd, want) {
			t.Errorf("hello command missing %q:\n%s", want, consoleCmd)
		}
	}

	// Starter handlers/service compile as a coherent example.
	b, _ = os.ReadFile(filepath.Join(dir, "internal/handlers/ping.go"))
	if !strings.Contains(string(b), "requests.EchoRequest") || !strings.Contains(string(b), "in.Bind(c)") || !strings.Contains(string(b), "NewPingHandler(greeter *services.Greeter)") {
		t.Errorf("ping handler missing request/service injection example:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "internal/handlers/home.go"))
	for _, want := range []string{"func (h *HomeHandler) Prefs", "func (h *HomeHandler) SavePrefs", "c.Session()", "c.Cookies()"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("home handler missing %q:\n%s", want, b)
		}
	}

	// The starter view must keep its template actions (not be eaten by the
	// scaffold renderer's own text/template pass).
	b, _ = os.ReadFile(filepath.Join(dir, "views/home.html"))
	view := string(b)
	for _, want := range []string{`{{define "content"}}`, `{{t "welcome"}}`} {
		if !strings.Contains(view, want) {
			t.Errorf("views/home.html missing %q:\n%s", want, view)
		}
	}
	b, _ = os.ReadFile(filepath.Join(dir, "views/prefs.html"))
	prefsView := string(b)
	for _, want := range []string{`{{define "content"}}`, `name="_csrf"`, `{{csrf}}`, `name="theme"`} {
		if !strings.Contains(prefsView, want) {
			t.Errorf("views/prefs.html missing %q:\n%s", want, prefsView)
		}
	}

	// secrets live in the gitignored .env, not the tracked config.toml
	b, _ = os.ReadFile(filepath.Join(dir, "config.toml"))
	cfg := string(b)
	if !strings.Contains(cfg, `key = "${APP_KEY}"`) || !strings.Contains(cfg, `secret = "${JWT_SECRET}"`) {
		t.Errorf("config.toml must reference secrets via short env placeholders:\n%s", cfg)
	}
	for _, want := range []string{"[queue]", "[cron]", "[storage]", "[mail]", "[sms]", "[session]", "[csrf]", "[cors]", "[ratelimit]", "[tracing]", "[cookie]", "[api_docs]"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config.toml missing section %q", want)
		}
	}
	// Runtime data stays outside the local object root (./storage/objects).
	for _, want := range []string{`database = "${DB_DATABASE:-storage/app.db}"`, `path = "${LOG_FILE_PATH:-./storage/logs/app.log}"`} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config.toml missing runtime path placeholder %q", want)
		}
	}
	envExampleBytes, err := os.ReadFile(filepath.Join(dir, ".env.example"))
	if err != nil {
		t.Fatalf("missing .env.example: %v", err)
	}
	envExample := string(envExampleBytes)
	for _, want := range []string{"# APP_NAME=demo", "# JWT_ISSUER=demo", "# ADMIN_JWT_ISSUER=demo", "# DB_PORT=0", "# DB_LOG_LEVEL="} {
		if !strings.Contains(envExample, want) {
			t.Errorf(".env.example missing %q", want)
		}
	}
	if strings.Contains(envExample, "{{") {
		t.Errorf(".env.example contains unrendered template action:\n%s", envExample)
	}
	envKeys := map[string]bool{}
	for _, line := range strings.Split(envExample, "\n") {
		trimmed := strings.TrimSpace(line)
		trimmed = strings.TrimPrefix(trimmed, "#")
		trimmed = strings.TrimSpace(trimmed)
		if key, _, ok := strings.Cut(trimmed, "="); ok {
			envKeys[key] = true
		}
	}
	placeholderRe := regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)`)
	for _, m := range placeholderRe.FindAllStringSubmatch(cfg, -1) {
		name := m[1]
		if name == "VAR" {
			continue
		}
		if !envKeys[name] {
			t.Errorf("config.toml placeholder %q is not listed in .env.example", name)
		}
	}
	b, _ = os.ReadFile(filepath.Join(dir, "README.md"))
	readme := string(b)
	for _, want := range []string{"go run . serve", "go run . token:issue", "go run . worker", "make event", "make job", "make notification", "make middleware", "make repository", "make test"} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md missing %q", want)
		}
	}
	b, _ = os.ReadFile(filepath.Join(dir, "app/console/worker.go"))
	if !strings.Contains(string(b), "func NewWorker()") || !strings.Contains(string(b), "EventDispatcher().Consume") || !strings.Contains(string(b), "Notifier().Consume") {
		t.Errorf("worker command missing consumers:\n%s", b)
	}
	// The generated examples package documents and compiles the main capabilities.
	for file, wants := range map[string][]string{
		"examples/auth.go":         {"JWT().Default().Sign", "PolicyRegistry().Can("},
		"examples/cache.go":        {"app.Cache()", "c.Set(", "lock.New("},
		"examples/crypto.go":       {"Cipher().Encrypt", "crypt.Encrypted", "HashPasswordDemo"},
		"examples/notification.go": {"Notifier().Send", "notifications.NewWelcome()"},
		"examples/queue_event.go":  {"EventDispatcher().EmitQueue", "Queue().Publish"},
		"examples/cron.go":         {"Cron().Add"},
		"examples/storage_http.go": {"Filesystem().Disk", "HTTPClient().Get"},
		"examples/captcha_ws.go":   {"Captcha().Generate", "WebSocket().Broadcast"},
		"examples/database.go":     {"repositories.NewPostRepository", "repo.Create", "ListCursor"},
		"examples/mail_sms.go":     {"app.Mailer().Send", "app.SMS().Send"},
		"examples/i18n.go":         {"app.I18n().TLang"},
		"examples/utils.go":        {"util.ToIntDefault", "util.ToPascalCase", "util.FormatDateTime"},
		"config/config.go":         {"func Register(", "func Sections("},
		"config/payment.go":        {`NewSection("payment"`, "Register(PaymentSection)"},
	} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Errorf("missing %s: %v", file, err)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(string(data), want) {
				t.Errorf("%s missing %q", file, want)
			}
		}
	}
	env, err := os.ReadFile(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatalf("missing .env: %v", err)
	}
	for _, want := range []string{"APP_KEY=base64:", "JWT_SECRET="} {
		if !strings.Contains(string(env), want) {
			t.Errorf(".env missing %q:\n%s", want, env)
		}
	}
	if info, err := os.Stat(filepath.Join(dir, ".env")); err != nil {
		t.Fatalf("stat .env: %v", err)
	} else if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf(".env permissions = %o, want 600", perm)
	}
	meta, err := ReadMetadata(dir)
	if err != nil {
		t.Fatalf("ReadMetadata: %v", err)
	}
	if meta.SchemaVersion != 1 || meta.FrameworkVersion == "" || meta.Template != TemplateName ||
		meta.TemplateVersion != TemplateVersion || meta.Module != "example.com/demo" || meta.AppName != "demo" {
		t.Fatalf("metadata = %+v", meta)
	}
	if info, err := os.Stat(filepath.Join(dir, MetadataFile)); err != nil {
		t.Fatalf("stat metadata: %v", err)
	} else if perm := info.Mode().Perm(); perm != 0o644 {
		t.Fatalf("metadata permissions = %o, want 644", perm)
	}
}

func assertNoScaffoldTemp(t *testing.T, parent string) {
	t.Helper()
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", parent, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".axon-scaffold-") {
			t.Fatalf("leftover scaffold temp directory %q", e.Name())
		}
	}
}

func TestGenerateRollsBackOnFailure(t *testing.T) {
	t.Run("render failure leaves no target or temp", func(t *testing.T) {
		parent := t.TempDir()
		dir := filepath.Join(parent, "demo")
		hooks := generateHooks{render: func(src, dst string, data any) error {
			if strings.HasSuffix(dst, "main.go") {
				return errors.New("injected render failure")
			}
			return render(src, dst, data)
		}}
		if err := generateWithHooks(dir, "example.com/demo", "", hooks); err == nil {
			t.Fatal("Generate should fail on injected render error")
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("target dir exists after failed render: %v", err)
		}
		assertNoScaffoldTemp(t, parent)
	})

	t.Run("render failure keeps preexisting empty target empty", func(t *testing.T) {
		parent := t.TempDir()
		dir := filepath.Join(parent, "demo")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		hooks := generateHooks{render: func(src, dst string, data any) error {
			if strings.HasSuffix(dst, "README.md") {
				return errors.New("injected write failure")
			}
			return render(src, dst, data)
		}}
		if err := generateWithHooks(dir, "example.com/demo", "", hooks); err == nil {
			t.Fatal("Generate should fail on injected render error")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("preexisting target should remain: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("preexisting target is not empty after failed render: %v", entries)
		}
		assertNoScaffoldTemp(t, parent)
	})

	t.Run("metadata write failure leaves no target or temp", func(t *testing.T) {
		parent := t.TempDir()
		dir := filepath.Join(parent, "demo")
		hooks := generateHooks{writeMetadata: func(string, ProjectMetadata) error {
			return errors.New("injected metadata write failure")
		}}
		if err := generateWithHooks(dir, "example.com/demo", "", hooks); err == nil {
			t.Fatal("Generate should fail on injected metadata error")
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("target dir exists after failed metadata write: %v", err)
		}
		assertNoScaffoldTemp(t, parent)
	})
}
