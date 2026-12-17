package bootstrap_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/router"
)

type docsQuery struct {
	Limit int `query:"limit" validate:"min=1,max=100"`
}

type docsItem struct {
	ID string `json:"id"`
}

func docsProvider() []axon.Provider {
	return []axon.Provider{func(app *axon.Application) error {
		app.Router().GET("/api/items/:id", func(c *router.Context) {
			c.Success(map[string]any{"id": c.Param("id")})
		}).Name("api.items.show").
			Summary("Show item").
			Tags("items").
			Query(docsQuery{}).
			Response(200, "item", docsItem{})
		return nil
	}}
}

func TestBootstrapAPIDocsAndScalarUI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:       "test",
		Version:    "1.2.3",
		ConfigPath: cfgPath,
		Providers:  docsProvider(),
		Configure: func(cfg *config.Config) error {
			cfg.APIDocs.Enabled = true
			cfg.APIDocs.Title = "Demo API"
			cfg.APIDocs.Description = "Demo description"
			cfg.APIDocs.ScalarJSURL = "https://cdn.example.com/scalar.js"
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	h := app.Router().Handler()

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /openapi.json = %d %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("spec content-type = %q", ct)
	}
	if w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("spec route created a session: %v", w.Header().Values("Set-Cookie"))
	}
	var doc map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("spec json: %v", err)
	}
	if doc["openapi"] != "3.0.3" {
		t.Fatalf("openapi = %v", doc["openapi"])
	}
	info := doc["info"].(map[string]any)
	if info["title"] != "Demo API" || info["version"] != "1.2.3" || info["description"] != "Demo description" {
		t.Fatalf("info = %v", info)
	}
	paths := doc["paths"].(map[string]any)
	itemPath, ok := paths["/api/items/{id}"].(map[string]any)
	if !ok {
		t.Fatalf("paths = %v", paths)
	}
	op, ok := itemPath["get"].(map[string]any)
	if !ok || op["operationId"] != "api.items.show" {
		t.Fatalf("operation = %v", itemPath)
	}
	if _, exists := paths["/openapi.json"]; exists {
		t.Fatal("raw docs spec route leaked into OpenAPI paths")
	}
	if _, exists := paths["/docs"]; exists {
		t.Fatal("raw docs UI route leaked into OpenAPI paths")
	}

	// Both docs routes are raw: no session cookie/CSRF/rate-limit overhead.
	wd := httptest.NewRecorder()
	h.ServeHTTP(wd, httptest.NewRequest(http.MethodGet, "/docs", nil))
	if wd.Code != http.StatusOK {
		t.Fatalf("GET /docs = %d %s", wd.Code, wd.Body.String())
	}
	if ct := wd.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("docs content-type = %q", ct)
	}
	page := wd.Body.String()
	for _, want := range []string{
		`<title>Demo API</title>`,
		`id="api-reference"`,
		`data-url="/openapi.json"`,
		`src="https://cdn.example.com/scalar.js"`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("docs page missing %q:\n%s", want, page)
		}
	}
	if wd.Header().Get("Set-Cookie") != "" {
		t.Fatalf("docs route created a session: %v", wd.Header().Values("Set-Cookie"))
	}
}

func TestBootstrapAPIDocsDisabledByDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath, Providers: docsProvider(),
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	h := app.Router().Handler()
	for _, path := range []string{"/openapi.json", "/docs"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code == http.StatusOK {
			t.Fatalf("GET %s unexpectedly succeeded with api_docs disabled: %s", path, w.Body.String())
		}
	}
}

func TestBootstrapRejectsAPIDocsInProduction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		MailDrivers: productionMailDrivers(),
		SmsDrivers:  productionSmsDrivers(),
		Configure: func(cfg *config.Config) error {
			configureProductionBase(cfg, filepath.Join(t.TempDir(), "app.log"))
			cfg.APIDocs.Enabled = true
			cfg.APIDocs.ScalarJSURL = "https://cdn.example.com/scalar.js"
			return nil
		},
	})
	bootstrap.RunCloseHooks()
	if err == nil || !strings.Contains(err.Error(), "api_docs.enabled must be false in production") {
		t.Fatalf("Bootstrap error = %v, want production api_docs rejection", err)
	}
}

func TestBootstrapRejectsInvalidAPIDocsConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	for name, mutate := range map[string]func(*config.Config){
		"invalid ui":       func(c *config.Config) { c.APIDocs.UI = "bogus" },
		"same paths":       func(c *config.Config) { c.APIDocs.Path = c.APIDocs.SpecPath },
		"bad spec path":    func(c *config.Config) { c.APIDocs.SpecPath = "openapi.json" },
		"space spec path":  func(c *config.Config) { c.APIDocs.SpecPath = " /openapi.json" },
		"space docs path":  func(c *config.Config) { c.APIDocs.Path = "/docs " },
		"empty scalar js":  func(c *config.Config) { c.APIDocs.ScalarJSURL = "" },
		"bad scalar js":    func(c *config.Config) { c.APIDocs.ScalarJSURL = "javascript:alert(1)" },
		"proto-rel scalar": func(c *config.Config) { c.APIDocs.ScalarJSURL = "//evil.example/standalone.js" },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := bootstrap.Bootstrap(bootstrap.Options{
				Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
				Configure: func(cfg *config.Config) error {
					cfg.APIDocs.Enabled = true
					cfg.APIDocs.ScalarJSURL = "https://cdn.example.com/scalar.js"
					mutate(cfg)
					return nil
				},
			})
			if err == nil {
				bootstrap.RunCloseHooks()
				t.Fatal("Bootstrap accepted invalid api_docs config")
			}
		})
	}
}

func TestDocsGenerateCommand(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	root, err := bootstrap.NewRootCommand(bootstrap.Options{
		Name:       "test",
		Version:    "2.0.0",
		ConfigPath: cfgPath,
		Providers:  docsProvider(),
		Configure: func(cfg *config.Config) error {
			cfg.APIDocs.Title = "CLI API"
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	outPath := filepath.Join(t.TempDir(), "nested", "openapi.json")
	root.SetArgs([]string{"docs:generate", "--out", outPath})
	if err := root.Execute(); err != nil {
		t.Fatalf("docs:generate: %v", err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("output json: %v", err)
	}
	if doc["openapi"] != "3.0.3" {
		t.Fatalf("openapi = %v", doc["openapi"])
	}
	info := doc["info"].(map[string]any)
	if info["title"] != "CLI API" || info["version"] != "2.0.0" {
		t.Fatalf("info = %v", info)
	}
	paths := doc["paths"].(map[string]any)
	if _, ok := paths["/api/items/{id}"]; !ok {
		t.Fatalf("generated paths missing /api/items/{id}: %v", paths)
	}
	if _, exists := paths["/openapi.json"]; exists {
		t.Fatal("docs:generate included its own docs route")
	}

	root.SetArgs([]string{"docs:generate", "--format", "yaml"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "unsupported format") {
		t.Fatalf("unsupported format error = %v", err)
	}
}

func TestDocsGenerateStdoutStaysValidJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	root, err := bootstrap.NewRootCommand(bootstrap.Options{
		Name:       "test",
		Version:    "2.1.0",
		ConfigPath: cfgPath,
		Providers:  docsProvider(),
		Configure: func(cfg *config.Config) error {
			// Trigger the cron memory-cache warning during boot; stdout must
			// still contain only the OpenAPI JSON.
			cfg.Cron.Enabled = true
			cfg.Cache.Driver = "memory"
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	var stdout strings.Builder
	root.SetOut(&stdout)
	root.SetArgs([]string{"docs:generate"})
	if err := root.Execute(); err != nil {
		t.Fatalf("docs:generate: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout.String()), &doc); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, stdout.String())
	}
	if doc["openapi"] != "3.0.3" {
		t.Fatalf("openapi = %v", doc["openapi"])
	}
}
