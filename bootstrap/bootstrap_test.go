package bootstrap_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/cookie"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/sms"
	"github.com/yekern/axon/support"
)

func writeLocales(t *testing.T, dir string) string {
	t.Helper()
	locales := filepath.Join(dir, "locales")
	if err := os.MkdirAll(locales, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locales, "zh.toml"), []byte("hello = \"你好\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locales, "en.toml"), []byte("hello = \"Hello\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return locales
}

func testConfig(t *testing.T, redisAddr string) string {
	t.Helper()
	dir := t.TempDir()
	locales := writeLocales(t, dir)
	toml := fmt.Sprintf(`
[app]
name = "test"
env = "local"
key = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

[i18n]
default = "zh"
languages = ["zh", "en"]
dir = %q

[database]
default = "main"

[database.connections.main]
driver = "sqlite"
database = %q

[redis]
addr = %q

[cache]
driver = "memory"

[cron]
enabled = false

[jwt]
default = "default"

[jwt.guards.default]
secret = "0123456789abcdef0123456789abcdef"
`, locales, filepath.Join(dir, "app.db"), redisAddr)
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(toml), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestConfigure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())

	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:       "test",
		Version:    "0.0.0",
		ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.Storage.Disks["documents"] = config.StorageDisk{Driver: "local", Path: "/documents"}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()

	fs := app.Filesystem()
	if fs == nil {
		t.Fatal("Filesystem is nil")
	}
	if _, err := fs.Disk("documents"); err != nil {
		t.Fatalf("documents disk not configured by Configure: %v", err)
	}
}

func TestBootstrapCookie(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:       "test",
		Version:    "0.0.0",
		ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/cookie/set", func(c *router.Context) {
				mgr := c.Cookies()
				if mgr == nil {
					c.Fail(axonhttp.ErrInternal)
					return
				}
				if err := mgr.Set(c.Context, "pref", "zh", cookie.WithMaxAge(60)); err != nil {
					c.Fail(axonhttp.ErrInternal)
					return
				}
				c.Success(nil)
			})
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	if app.Cookie() == nil {
		t.Fatal("Application.Cookie() is nil")
	}
	rec := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cookie/set", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie set status = %d body=%s", rec.Code, rec.Body.String())
	}
	var set *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "pref" {
			set = ck
		}
	}
	if set == nil || set.Value != "zh" || !set.HttpOnly || set.SameSite != http.SameSiteLaxMode {
		t.Fatalf("Set-Cookie = %v", rec.Header().Values("Set-Cookie"))
	}
}

func TestBootstrapRejectsInvalidCookieConfig(t *testing.T) {
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:       "test",
		Version:    "0.0.0",
		ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.Cookie.SameSite = "bogus"
			return nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "cookie.same_site") {
		t.Fatalf("invalid cookie.same_site err = %v, want validation error", err)
	}
}

type bootstrapTestAuthorizer struct{ allowUser string }

func (a bootstrapTestAuthorizer) Check(id *support.Identity, required []string) bool {
	return id != nil && id.UserID == a.allowUser && len(required) == 1 && required[0] == "article:update"
}

// TestBootstrapContextCan verifies the assembled app injects app.Authorizer()
// (including Options.Authorizer overrides) under support.AuthorizerKey so
// Context.Can works end-to-end without a Policy.
func TestBootstrapContextCan(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:       "test",
		Version:    "0.0.0",
		ConfigPath: cfgPath,
		Authorizer: bootstrapTestAuthorizer{allowUser: "u1"},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/can", func(c *router.Context) {
				c.Set(string(support.IdentityKey), &support.Identity{UserID: c.Query("u")})
				c.String(http.StatusOK, fmt.Sprint(c.Can("article:update", struct{}{})))
			})
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()

	for _, tc := range []struct{ path, want string }{
		{"/can?u=u1", "true"},
		{"/can?u=u2", "false"},
		{"/can", "false"},
	} {
		w := httptest.NewRecorder()
		app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != http.StatusOK || w.Body.String() != tc.want {
			t.Fatalf("GET %s = %d %q, want 200 %q", tc.path, w.Code, w.Body.String(), tc.want)
		}
	}
}

type bootstrapTestNotification struct{}

func (bootstrapTestNotification) Channels() []string { return []string{"mail"} }

func (bootstrapTestNotification) Mail() *mail.Message {
	return &mail.Message{To: []string{"a@example.com"}, Subject: "S", Text: "T"}
}

func (bootstrapTestNotification) Sms() *sms.SendRequest { return nil }

func (bootstrapTestNotification) Ws() (string, any) { return "", nil }

func TestBootstrapNotifier(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	var sawWS, sawNotifier bool
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			sawWS = a.WebSocket() != nil
			sawNotifier = a.Notifier() != nil
			a.Router().GET("/notify", func(c *router.Context) {
				if err := a.Notifier().Send(c.Request.Context(), bootstrapTestNotification{}); err != nil {
					c.String(http.StatusInternalServerError, err.Error())
					return
				}
				c.String(http.StatusOK, "ok")
			})
			a.Router().GET("/notify-async", func(c *router.Context) {
				if err := a.Notifier().SendAsync(c.Request.Context(), bootstrapTestNotification{}); err != nil {
					c.String(http.StatusInternalServerError, err.Error())
					return
				}
				c.String(http.StatusOK, "ok")
			})
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	if !sawWS || !sawNotifier {
		t.Fatalf("provider saw ws=%v notifier=%v, want both non-nil", sawWS, sawNotifier)
	}
	if app.WebSocket() == nil || app.Notifier() == nil {
		t.Fatal("assembled WebSocket/Notifier must be non-nil")
	}
	for _, path := range []string{"/notify", "/notify-async"} {
		w := httptest.NewRecorder()
		app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK || w.Body.String() != "ok" {
			t.Fatalf("GET %s = %d %q", path, w.Code, w.Body.String())
		}
	}
}

type bootstrapTraceCollector struct {
	coltracepb.UnimplementedTraceServiceServer
	mu    sync.Mutex
	spans []bootstrapCollectedSpan
}

type bootstrapCollectedSpan struct {
	name    string
	service string
}
