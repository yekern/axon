package bootstrap_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/captcha"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/cookie"
	"github.com/yekern/axon/cron"
	"github.com/yekern/axon/crypt"
	"github.com/yekern/axon/event"
	"github.com/yekern/axon/filesystem"
	"github.com/yekern/axon/httpclient"
	"github.com/yekern/axon/i18n"
	"github.com/yekern/axon/notification"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/validate"
	"github.com/yekern/axon/view"
	"github.com/yekern/axon/websocket"
)

type t93Captcha struct{}

func (t93Captcha) Generate(context.Context) (string, captcha.Payload, error) {
	return "id", captcha.Payload{}, nil
}
func (t93Captcha) Verify(context.Context, string, string) bool { return false }

func TestBootstrapNonCoreOptionsInjectionAndProviderRejection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	cfgDir := filepath.Dir(cfgPath)
	locales := writeLocales(t, t.TempDir())
	_ = cfgDir

	cipher, err := crypt.NewCipher("base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if err != nil {
		t.Fatal(err)
	}
	memCache, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = memCache.Clear(context.Background()) })
	cookieMgr := cookie.New(config.CookieConfig{Path: "/", SameSite: "lax"}, cipher)
	fs, err := filesystem.New(config.StorageConfig{Default: "main", Disks: map[string]config.StorageDisk{
		"main": {Driver: "local", Path: "/custom"},
	}}, "")
	if err != nil {
		t.Fatal(err)
	}
	hc := httpclient.New(config.HttpClientConfig{}, zap.NewNop())
	cq := &captureQueue{}
	mailer := &recordingMailer{}
	smsSender := &prodStubSMSSender{}
	i18nMgr, err := i18n.New(config.I18nConfig{Default: "zh", Languages: []string{"zh", "en"}, Dir: locales})
	if err != nil {
		t.Fatal(err)
	}
	capSvc := t93Captcha{}
	sessionMgr := session.New(memCache, config.SessionConfig{CookieName: "custom_session", TTL: 60, Path: "/", SameSite: "lax"})
	scheduler := cron.New(config.CronConfig{Enabled: false}, zap.NewNop(), memCache)
	validator := validate.New(i18nMgr)
	viewDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(viewDir, "index.html"), []byte("<h1>ok</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	renderer, err := view.New(viewDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	wsMgr := websocket.NewManager(config.WSConfig{Heartbeat: 30, HandshakeTimeout: 5}, nil)
	notifier := notification.New(mailer, smsSender, wsMgr, cq)
	dispatcher := event.NewDispatcher()

	var setterErrs []string
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "t93", Version: "0.0.0", ConfigPath: cfgPath,
		Cipher:          cipher,
		Cookie:          cookieMgr,
		Filesystem:      fs,
		HTTPClient:      hc,
		Queue:           cq,
		Mailer:          mailer,
		SMS:             smsSender,
		I18n:            i18nMgr,
		Captcha:         capSvc,
		Session:         sessionMgr,
		Cron:            scheduler,
		Validator:       validator,
		View:            renderer,
		WebSocket:       wsMgr,
		Notifier:        notifier,
		EventDispatcher: dispatcher,
		Configure: func(cfg *config.Config) error {
			// Prove the default constructors for overridden abilities are skipped.
			cfg.Storage.Disks = map[string]config.StorageDisk{"bad": {Driver: "bogus"}}
			cfg.Queue.Driver = "bogus"
			cfg.Sms.Driver = "bogus"
			cfg.Mail.Driver = "bogus"
			cfg.I18n.Dir = filepath.Join(t.TempDir(), "missing")
			cfg.Captcha.Mode = "bogus"
			cfg.View.Dir = filepath.Join(t.TempDir(), "missing-view")
			return nil
		},
		Providers: []axon.Provider{func(a *axon.Application) error {
			checks := []struct {
				name string
				err  error
			}{
				{"cookie", a.SetCookie(nil)},
				{"filesystem", a.SetFilesystem(nil)},
				{"http client", a.SetHTTPClient(nil)},
				{"queue", a.SetQueue(nil)},
				{"mailer", a.SetMailer(nil)},
				{"sms", a.SetSMS(nil)},
				{"i18n", a.SetI18n(nil)},
				{"captcha", a.SetCaptcha(nil)},
				{"session", a.SetSession(nil)},
				{"cron", a.SetCron(nil)},
				{"validator", a.SetValidator(nil)},
				{"view", a.SetView(nil)},
				{"websocket", a.SetWebSocket(nil)},
				{"notifier", a.SetNotifier(nil)},
				{"event dispatcher", a.SetEventDispatcher(nil)},
			}
			for _, c := range checks {
				if c.err == nil || !strings.Contains(c.err.Error(), c.name) ||
					!strings.Contains(c.err.Error(), "bootstrap.Options") ||
					!strings.Contains(c.err.Error(), "deprecated") {
					setterErrs = append(setterErrs, fmtSetterErr(c.name, c.err))
				}
			}
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer app.Close()
	if len(setterErrs) != 0 {
		t.Fatalf("provider-phase non-core setter errors: %v", setterErrs)
	}
	if app.Cookie() != cookieMgr || app.Filesystem() != fs || app.HTTPClient() != hc ||
		app.Queue() != cq || app.Mailer() != mailer || app.SMS() != smsSender ||
		app.I18n() != i18nMgr || app.Captcha() != capSvc || app.Session() != sessionMgr ||
		app.Cron() != scheduler || app.Validator() != validator || app.View() != renderer ||
		app.WebSocket() != wsMgr || app.Notifier() != notifier || app.EventDispatcher() != dispatcher {
		t.Fatal("Options construction-time non-core injections were not applied or were replaced")
	}
}

func fmtSetterErr(name string, err error) string {
	if err == nil {
		return name + ": nil error"
	}
	return name + ": " + err.Error()
}

func TestManualApplicationNonCoreSettersBeforeSealCompatibility(t *testing.T) {
	app := axon.NewApplication("manual", "0.0.0")
	mailer := &recordingMailer{}
	cq := &captureQueue{}
	wsMgr := websocket.NewManager(config.WSConfig{Heartbeat: 30, HandshakeTimeout: 5}, nil)
	if err := app.SetMailer(mailer); err != nil {
		t.Fatalf("manual SetMailer: %v", err)
	}
	if err := app.SetQueue(cq); err != nil {
		t.Fatalf("manual SetQueue: %v", err)
	}
	if err := app.SetWebSocket(wsMgr); err != nil {
		t.Fatalf("manual SetWebSocket: %v", err)
	}
	if app.Mailer() != mailer || app.Queue() != cq || app.WebSocket() != wsMgr {
		t.Fatal("manual Application setters did not store values before SealCore")
	}
	app.SealCore()
	if err := app.SetMailer(nil); err == nil || !strings.Contains(err.Error(), "bootstrap.Options") {
		t.Fatalf("SealCore SetMailer error = %v", err)
	}
	if app.Mailer() != mailer {
		t.Fatal("rejected manual SetMailer mutated mailer")
	}
	wsMgr.Close()
}
