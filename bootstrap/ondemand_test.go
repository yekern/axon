package bootstrap_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/router"
)

func TestBootstrapOnDemandDisablesOptionalAbilitiesWithoutRedis(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfgPath := testConfig(t, "127.0.0.1:1") // no Redis listening; must not dial when disabled
	off := false
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "on-demand", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.Redis.Enabled = &off
			cfg.JWT.Enabled = &off
			cfg.I18n.Enabled = &off
			cfg.WS.Enabled = &off
			cfg.Queue.Enabled = &off
			cfg.Cron.Enabled = false
			cfg.APIDocs.Enabled = false
			cfg.Cache.Driver = "memory"
			cfg.JWT.Secret = ""
			cfg.JWT.Guards = nil
			cfg.I18n.Dir = filepath.Join(t.TempDir(), "missing-locales")
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/api/ping", func(c *router.Context) {
				c.Success(map[string]any{"ok": true})
			})
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap on-demand disabled: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	if app.Redis() != nil || app.JWT() != nil || app.I18n() != nil || app.WebSocket() != nil || app.Queue() != nil {
		t.Fatalf("optional abilities assembled despite disabled flags: redis=%v jwt=%v i18n=%v ws=%v queue=%v",
			app.Redis(), app.JWT(), app.I18n(), app.WebSocket(), app.Queue())
	}
	if app.DB() == nil || app.Cache() == nil || app.Validator() == nil || app.Router() == nil {
		t.Fatal("core abilities missing in on-demand bootstrap")
	}
	for _, path := range []string{"/healthz", "/readyz"} {
		w := httptest.NewRecorder()
		app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/ping", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("GET /api/ping = %d %s", w.Code, w.Body.String())
	}
}
