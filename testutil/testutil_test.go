package testutil_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/yekern/axon/config"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
	"github.com/yekern/axon/testutil"
)

func TestApp(t *testing.T) {
	app := testutil.NewApp(t)
	if app.Router == nil {
		t.Fatal("Router is nil")
	}
	app.Router.GET("/ping", func(c *router.Context) {
		c.Success(map[string]string{"pong": "1"})
	})
	var env struct {
		Code int               `json:"code"`
		Data map[string]string `json:"data"`
	}
	app.GET("/ping").Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&env)
	if env.Data["pong"] != "1" {
		t.Fatalf("ping data = %+v", env.Data)
	}

	cfg := &config.Config{
		App:    config.AppConfig{URL: "https://example.test"},
		Server: config.ServerConfig{MaxBodyBytes: 64},
	}
	mw := func(c *router.Context) {
		c.Set("mw", "seen")
		c.Next()
	}
	app2 := testutil.NewApp(t, testutil.WithConfig(cfg), testutil.WithMiddleware(mw))
	if app2.Config != cfg {
		t.Fatal("Config not stored")
	}
	app2.Router.GET("/cfg", func(c *router.Context) {
		v, _ := c.Get(support.ConfigKey)
		gotCfg, _ := v.(*config.Config)
		mwv, _ := c.Get("mw")
		c.Success(map[string]any{"cfgSame": gotCfg == cfg, "mw": mwv})
	}).Name("cfg.named")
	// Config App.URL feeds the router URL generator (registered before Build).
	app2.Router.GET("/named/:id", func(c *router.Context) {
		u, err := c.URL().ToAbsolute("cfg.named", map[string]string{"id": "7"})
		if err != nil {
			c.Fail(axonhttp.ErrInternal)
			return
		}
		c.Success(u)
	})
	app2.Router.POST("/limited", func(c *router.Context) {
		var body map[string]any
		_ = c.ShouldBindJSON(&body)
		c.Success(body)
	})

	var cfgEnv struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	app2.GET("/cfg").Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&cfgEnv)
	if cfgEnv.Data["cfgSame"] != true || cfgEnv.Data["mw"] != "seen" {
		t.Fatalf("config/middleware data = %+v", cfgEnv.Data)
	}
	var urlEnv struct {
		Data string `json:"data"`
	}
	app2.GET("/named/7").Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&urlEnv)
	if urlEnv.Data != "https://example.test/cfg" {
		t.Fatalf("ToAbsolute = %q", urlEnv.Data)
	}

	// WithConfig Server.MaxBodyBytes is enforced by the harness BodyLimit.
	app2.POST("/limited").WithJSON(map[string]any{"ok": 1}).Do().AssertStatus(http.StatusOK).AssertCode(0)
	app2.POST("/limited").WithJSON(map[string]any{"data": strings.Repeat("x", 128)}).
		Do().AssertStatus(http.StatusRequestEntityTooLarge).AssertCode(axonhttp.ErrPayloadTooLarge.Code)
}

func TestRequest(t *testing.T) {
	app := testutil.NewApp(t)
	type reqResult struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}

	app.Router.GET("/req", func(c *router.Context) {
		c.Success(map[string]any{"method": "GET", "hdr": c.GetHeader("X-Test")})
	})
	app.Router.POST("/req", func(c *router.Context) {
		var body map[string]any
		_ = c.ShouldBindJSON(&body)
		c.Success(map[string]any{
			"method": "POST",
			"name":   body["name"],
			"hdr":    c.GetHeader("X-Test"),
			"ct":     c.GetHeader("Content-Type"),
		})
	})
	app.Router.PUT("/req", func(c *router.Context) {
		c.Success(map[string]any{"method": "PUT"})
	})
	app.Router.DELETE("/req", func(c *router.Context) {
		c.Success(map[string]any{"method": "DELETE"})
	})

	var res reqResult
	// Path normalization: "req" -> "/req"; WithHeader reaches the handler.
	app.GET("req").WithHeader("X-Test", "v1").Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&res)
	if res.Data["method"] != "GET" || res.Data["hdr"] != "v1" {
		t.Fatalf("GET result = %+v", res.Data)
	}

	res = reqResult{}
	app.POST("/req").WithHeader("X-Test", "v2").WithJSON(map[string]any{"name": "axon"}).
		Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&res)
	if res.Data["method"] != "POST" || res.Data["name"] != "axon" || res.Data["hdr"] != "v2" || res.Data["ct"] != "application/json" {
		t.Fatalf("POST result = %+v", res.Data)
	}
	res = reqResult{}
	app.POST("/req").WithHeader("Content-Type", "application/vnd.api+json").WithJSON(map[string]any{"name": "vendor"}).
		Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&res)
	if res.Data["name"] != "vendor" || res.Data["ct"] != "application/vnd.api+json" {
		t.Fatalf("POST explicit content-type result = %+v", res.Data)
	}

	res = reqResult{}
	app.PUT("/req").Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&res)
	if res.Data["method"] != "PUT" {
		t.Fatalf("PUT result = %+v", res.Data)
	}
	res = reqResult{}
	app.DELETE("/req").Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&res)
	if res.Data["method"] != "DELETE" {
		t.Fatalf("DELETE result = %+v", res.Data)
	}
}

func TestWithAuth(t *testing.T) {
	app := testutil.NewApp(t)
	userOf := func(c *router.Context) string {
		if id := c.Identity(); id != nil {
			return id.UserID
		}
		return ""
	}
	app.Router.GET("/me", func(c *router.Context) {
		c.Success(map[string]string{"user": userOf(c)})
	}).Auth()
	app.Router.GET("/optional", func(c *router.Context) {
		c.Success(map[string]string{"user": userOf(c)})
	}).AuthOptional()
	app.Router.GET("/admin", func(c *router.Context) {
		c.Success(map[string]string{"user": userOf(c)})
	}).Auth().Perm("admin:read")
	app.Router.GET("/permonly", func(c *router.Context) {
		c.Success(map[string]string{"user": userOf(c)})
	}).Perm("p")

	var env struct {
		Data map[string]string `json:"data"`
	}
	// Anonymous requests.
	app.GET("/me").Do().AssertStatus(http.StatusUnauthorized).AssertCode(axonhttp.ErrUnauthorized.Code)
	app.GET("/optional").Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&env)
	if env.Data["user"] != "" {
		t.Fatalf("optional anonymous user = %q", env.Data["user"])
	}
	app.GET("/admin").Do().AssertStatus(http.StatusUnauthorized).AssertCode(axonhttp.ErrUnauthorized.Code)
	app.GET("/permonly").Do().AssertStatus(http.StatusForbidden).AssertCode(axonhttp.ErrForbidden.Code)

	// WithAuth injects identity directly (no JWT).
	id := &support.Identity{UserID: "u1", TenantID: "t1", Roles: []string{"admin"}}
	env.Data = nil
	app.GET("/me").WithAuth(id).Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&env)
	if env.Data["user"] != "u1" {
		t.Fatalf("me user = %q", env.Data["user"])
	}
	env.Data = nil
	app.GET("/optional").WithAuth(id).Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&env)
	if env.Data["user"] != "u1" {
		t.Fatalf("optional authed user = %q", env.Data["user"])
	}
	env.Data = nil
	app.GET("/admin").WithAuth(id).Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&env)
	if env.Data["user"] != "u1" {
		t.Fatalf("admin user = %q", env.Data["user"])
	}
	// Identity is visible on .Perm()-only routes (auth factory never runs).
	env.Data = nil
	app.GET("/permonly").WithAuth(id).Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&env)
	if env.Data["user"] != "u1" {
		t.Fatalf("permonly user = %q", env.Data["user"])
	}
	// WithAuth(nil) clears a previously-set identity on the same Request.
	reused := app.GET("/me").WithAuth(id)
	reused.Do().AssertStatus(http.StatusOK).AssertCode(0)
	reused.WithAuth(nil).Do().AssertStatus(http.StatusUnauthorized).AssertCode(axonhttp.ErrUnauthorized.Code)

	// WithAuthFactory overrides auth/perm middleware (JWT/authorizer stubs).
	app2 := testutil.NewApp(t, testutil.WithAuthFactory(
		func(router.AuthMode, string) router.MiddlewareFunc {
			return func(c *router.Context) {
				c.Fail(&axonhttp.Error{Code: 20001, HTTP: 200, Message: "stub-auth-denied"})
				c.Abort()
			}
		},
		func([]string) router.MiddlewareFunc {
			return func(c *router.Context) {
				c.Fail(&axonhttp.Error{Code: 20002, HTTP: 200, Message: "stub-perm-denied"})
				c.Abort()
			}
		},
	))
	app2.Router.GET("/x", func(c *router.Context) { c.Success("ok") }).Auth()
	app2.Router.GET("/y", func(c *router.Context) { c.Success("ok") }).Perm("p")
	app2.GET("/x").Do().AssertStatus(http.StatusOK).AssertCode(20001)
	app2.GET("/y").Do().AssertStatus(http.StatusOK).AssertCode(20002)
}

func TestAssert(t *testing.T) {
	app := testutil.NewApp(t)
	app.Router.GET("/ok", func(c *router.Context) {
		c.Success(map[string]string{"hello": "world"})
	})
	app.Router.GET("/fail", func(c *router.Context) {
		c.Fail(&axonhttp.Error{
			Code:    20001,
			HTTP:    422,
			Message: "bad input",
			Data:    map[string]string{"field": "name"},
		})
	})
	app.Router.GET("/nf", func(c *router.Context) { c.Fail(axonhttp.ErrNotFound) })
	app.Router.GET("/plain", func(c *router.Context) {
		b, _ := json.Marshal(map[string]string{"x": "y"})
		c.Data(http.StatusOK, "application/json", b)
	})

	var success struct {
		Code    int               `json:"code"`
		Message string            `json:"message"`
		Data    map[string]string `json:"data"`
	}
	app.GET("/ok").Do().AssertStatus(http.StatusOK).AssertCode(0).JSON(&success)
	if success.Message != "success" || success.Data["hello"] != "world" {
		t.Fatalf("success envelope = %+v", success)
	}

	var fail struct {
		Code    int               `json:"code"`
		Message string            `json:"message"`
		Data    map[string]string `json:"data"`
	}
	app.GET("/fail").Do().AssertStatus(http.StatusUnprocessableEntity).AssertCode(20001).JSON(&fail)
	if fail.Message != "bad input" || fail.Data["field"] != "name" {
		t.Fatalf("fail envelope = %+v", fail)
	}
	app.GET("/nf").Do().AssertStatus(http.StatusNotFound).AssertCode(axonhttp.ErrNotFound.Code)

	// Plain JSON bodies still unmarshal via JSON (AssertCode requires the
	// envelope's code field and would fail on this body).
	var plain map[string]string
	app.GET("/plain").Do().AssertStatus(http.StatusOK).JSON(&plain)
	if plain["x"] != "y" {
		t.Fatalf("plain JSON = %+v", plain)
	}
}

type testItem struct {
	ID   uint `gorm:"primaryKey"`
	Name string
}

func TestDB(t *testing.T) {
	db := testutil.TestDB(t, testutil.WithModels(&testItem{}))
	if !db.Migrator().HasTable(&testItem{}) {
		t.Fatal("WithModels did not migrate testItem")
	}
	if err := db.Create(&testItem{Name: "a"}).Error; err != nil {
		t.Fatalf("create: %v", err)
	}
	var count int64
	if err := db.Model(&testItem{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("count = %d, %v", count, err)
	}

	// Each TestDB call is isolated.
	db2 := testutil.TestDB(t, testutil.WithModels(&testItem{}))
	var count2 int64
	if err := db2.Model(&testItem{}).Count(&count2).Error; err != nil || count2 != 0 {
		t.Fatalf("second DB count = %d, %v", count2, err)
	}

	// Concurrent writers must not hit SQLITE_LOCKED on the shared-cache DB.
	dbConc := testutil.TestDB(t, testutil.WithModels(&testItem{}))
	const writers = 6
	var wg sync.WaitGroup
	errCh := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := dbConc.Create(&testItem{Name: string(rune('a' + i))}).Error; err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent create: %v", err)
	}
	var concCount int64
	if err := dbConc.Model(&testItem{}).Count(&concCount).Error; err != nil || concCount != writers {
		t.Fatalf("concurrent count = %d, %v", concCount, err)
	}

	// Goose SQL migrations (single file Up/Down) run and are recorded.
	migDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(migDir, "00001_create_widgets.sql"),
		[]byte("-- +goose Up\nCREATE TABLE widgets (id INTEGER PRIMARY KEY, name TEXT);\n-- +goose Down\nDROP TABLE widgets;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	db3 := testutil.TestDB(t, testutil.WithMigrations(migDir))
	if err := db3.Exec("INSERT INTO widgets (name) VALUES ('w')").Error; err != nil {
		t.Fatalf("insert widget: %v", err)
	}
	var widgets int64
	if err := db3.Table("widgets").Count(&widgets).Error; err != nil || widgets != 1 {
		t.Fatalf("widgets count = %d, %v", widgets, err)
	}
	if !db3.Migrator().HasTable("goose_db_version") {
		t.Fatal("goose_db_version table missing")
	}

	// Explicit connection override (sqlite file).
	fileDB := filepath.Join(t.TempDir(), "explicit.db")
	db4 := testutil.TestDB(t,
		testutil.WithConnection(config.DatabaseConnection{Driver: "sqlite", Database: fileDB}),
		testutil.WithModels(&testItem{}),
	)
	if err := db4.Create(&testItem{Name: "file"}).Error; err != nil {
		t.Fatalf("explicit connection create: %v", err)
	}
	if _, err := os.Stat(fileDB); err != nil {
		t.Fatalf("explicit sqlite file missing: %v", err)
	}

	// Cleanup closes the connection when the test finishes.
	var closedDB *gorm.DB
	t.Run("cleanup", func(t *testing.T) {
		closedDB = testutil.TestDB(t)
	})
	if sqlDB, err := closedDB.DB(); err == nil {
		if err := sqlDB.Ping(); err == nil {
			t.Fatal("TestDB connection should be closed after test cleanup")
		}
	}
}
