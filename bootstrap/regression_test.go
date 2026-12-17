package bootstrap_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/router"
)

type recordingMailer struct{ calls int }

func (m *recordingMailer) Send(context.Context, mail.Message) error {
	m.calls++
	return nil
}

func TestBootstrapProviderMailerOverrideReachesNotifier(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	rec := &recordingMailer{}
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.SetMailer(rec)
			a.Router().GET("/notify", func(c *router.Context) {
				if err := a.Notifier().Send(c.Request.Context(), bootstrapTestNotification{}); err != nil {
					c.String(http.StatusInternalServerError, err.Error())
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

	w := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/notify", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /notify = %d %s", w.Code, w.Body.String())
	}
	if rec.calls != 1 {
		t.Fatalf("overridden mailer calls = %d, want 1", rec.calls)
	}
}

func TestBootstrapIPRateLimitRunsBeforeSessionAndCSRF(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.RateLimit = config.RateLimitConfig{
				Enabled: true, Driver: "memory", Requests: 1, Window: "1m", KeyBy: "ip",
			}
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().POST("/submit", func(c *router.Context) { c.Success("ok") })
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	h := app.Router().Handler()

	// First POST is rejected by CSRF (403), but still consumes the IP bucket;
	// the second request must be throttled (429) before Session/CSRF run.
	for i, want := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/submit", nil))
		if w.Code != want {
			t.Fatalf("request %d status = %d, want %d (body=%s)", i, w.Code, want, w.Body.String())
		}
		if i == 1 && w.Header().Get("Retry-After") == "" {
			t.Fatal("throttled response missing Retry-After")
		}
		if i == 1 && w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("throttled request created a session: %v", w.Header().Values("Set-Cookie"))
		}
	}
}
