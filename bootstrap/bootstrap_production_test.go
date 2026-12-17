package bootstrap_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/sms"
)

func prepareBootstrapGlobals(t *testing.T) {
	t.Helper()
	oldMode := gin.Mode()
	oldDBEnv := database.CurrentEnv()
	oldDBStrategy := database.IDStrategy()
	oldDBNode := database.SnowflakeNodeID()
	oldLogger := logger.Snapshot()
	t.Cleanup(func() {
		gin.SetMode(oldMode)
		database.SetEnv(oldDBEnv)
		database.SetIDStrategy(oldDBStrategy)
		_ = database.SetNodeID(oldDBNode)
		logger.Sync()
		logger.Restore(oldLogger)
	})
	if err := logger.Init(config.LogConfig{Level: "error", Format: "console", Output: "stdout"}); err != nil {
		t.Fatalf("logger.Init: %v", err)
	}
	gin.SetMode(gin.TestMode)
	database.SetEnv("previous-env")
	database.SetIDStrategy("auto")
	if err := database.SetNodeID(37); err != nil {
		t.Fatalf("SetNodeID: %v", err)
	}
}

type prodStubMailer struct{}

func (prodStubMailer) Send(context.Context, mail.Message) error { return nil }

type prodStubMailDriver struct{}

func (prodStubMailDriver) Name() string { return "prod-mail" }
func (prodStubMailDriver) Open(*config.MailConfig) (mail.Mailer, error) {
	return prodStubMailer{}, nil
}

type prodStubSMSSender struct{}

func (prodStubSMSSender) Send(context.Context, sms.SendRequest) (*sms.SendResult, error) {
	return &sms.SendResult{}, nil
}

type prodStubSMSDriver struct{}

func (prodStubSMSDriver) Name() string { return "prod-sms" }
func (prodStubSMSDriver) Open(*config.SmsConfig) (sms.Sender, error) {
	return prodStubSMSSender{}, nil
}

func productionMailDrivers() []mail.Driver { return []mail.Driver{prodStubMailDriver{}} }
func productionSmsDrivers() []sms.Driver   { return []sms.Driver{prodStubSMSDriver{}} }

func configureProductionBase(cfg *config.Config, logPath string) {
	cfg.App.Env = "production"
	cfg.Session.Secure = true
	cfg.Cookie.Secure = true
	cfg.Cache.Driver = "redis"
	cfg.Mail.Driver = "prod-mail"
	cfg.Sms.Driver = "prod-sms"
	cfg.APIDocs.Enabled = false
	cfg.Log.File.Path = logPath
}

func TestBootstrapProductionSecurityValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name   string
		mutate func(*config.Config)
		want   string
	}{
		{
			name:   "insecure_session",
			mutate: func(c *config.Config) { c.Session.Secure = false },
			want:   "session.secure must be true in production",
		},
		{
			name:   "insecure_cookie",
			mutate: func(c *config.Config) { c.Cookie.Secure = false },
			want:   "cookie.secure must be true in production",
		},
		{
			name:   "csrf_disabled",
			mutate: func(c *config.Config) { c.Csrf.Enabled = false },
			want:   "csrf.enabled must be true in production",
		},
		{
			name:   "csrf_unsafe_safe_method",
			mutate: func(c *config.Config) { c.Csrf.SafeMethods = []string{"GET", "POST"} },
			want:   "csrf.safe_methods contains",
		},
		{
			name:   "http_client_skip_verify",
			mutate: func(c *config.Config) { c.HttpClient.SkipVerify = true },
			want:   "http_client.skip_verify must be false in production",
		},
		{
			name:   "wildcard_proxy",
			mutate: func(c *config.Config) { c.Server.TrustedProxies = []string{"*"} },
			want:   "trusted_proxies",
		},
		{
			name:   "all_addresses_proxy",
			mutate: func(c *config.Config) { c.Server.TrustedProxies = []string{"0.0.0.0/0"} },
			want:   "trusts all addresses",
		},
		{
			name: "api_docs_enabled",
			mutate: func(c *config.Config) {
				c.APIDocs.Enabled = true
				c.APIDocs.ScalarJSURL = "https://cdn.example.com/scalar.js"
			},
			want: "api_docs.enabled must be false in production",
		},
		{
			name:   "production_memory_cache",
			mutate: func(c *config.Config) { c.Cache.Driver = "memory" },
			want:   "production requires a multi-instance cache backend",
		},
		{
			name:   "production_ristretto_cache",
			mutate: func(c *config.Config) { c.Cache.Driver = "ristretto" },
			want:   "production requires a multi-instance cache backend",
		},
		{
			name: "rocketmq_missing_endpoint",
			mutate: func(c *config.Config) {
				c.Queue.Driver = "rocketmq"
			},
			want: "no endpoint",
		},
		{
			name: "rocketmq_half_credentials",
			mutate: func(c *config.Config) {
				c.Queue.Driver = "rocketmq"
				c.Queue.RocketMQ = config.RocketMQConfig{Endpoint: "127.0.0.1:9876", AccessKey: "ak"}
			},
			want: "access_key and secret_key",
		},
		{
			name: "nsq_empty_nsqd",
			mutate: func(c *config.Config) {
				c.Queue.Driver = "nsq"
			},
			want: "no nsqd",
		},
		{
			name: "nsq_invalid_nsqd",
			mutate: func(c *config.Config) {
				c.Queue.Driver = "nsq"
				c.Queue.NSQ.NSQD = []string{"not-an-address"}
			},
			want: "invalid nsqd",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mr := miniredis.RunT(t)
			cfgPath := testConfig(t, mr.Addr())
			logPath := filepath.Join(t.TempDir(), "app.log")
			_, err := bootstrap.Bootstrap(bootstrap.Options{
				Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
				MailDrivers: productionMailDrivers(),
				SmsDrivers:  productionSmsDrivers(),
				Configure: func(cfg *config.Config) error {
					configureProductionBase(cfg, logPath)
					tc.mutate(cfg)
					return nil
				},
			})
			bootstrap.RunCloseHooks()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Bootstrap error = %v, want %q", err, tc.want)
			}
		})
	}
}

type staticQueueDriver struct {
	name string
	q    queue.Queue
}

func (d staticQueueDriver) Name() string { return d.name }
func (d staticQueueDriver) Open(config.QueueConfig, *goredis.Client) (queue.Queue, error) {
	return d.q, nil
}

type probeQueue struct {
	probeErr error
}

func (q *probeQueue) Publish(context.Context, string, *queue.Message, ...queue.PublishOption) error {
	return nil
}
func (q *probeQueue) Consume(context.Context, string, string, queue.Handler, ...queue.ConsumeOption) error {
	return nil
}
func (q *probeQueue) Close() error { return nil }
func (q *probeQueue) Probe(context.Context) error {
	return q.probeErr
}

func TestBootstrapQueueProbeReportsFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	pq := &probeQueue{probeErr: errors.New("queue probe failed")}
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "queue-probe", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
		QueueDrivers: []queue.Driver{staticQueueDriver{name: "redis", q: pq}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	w := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "queue probe failed") {
		t.Fatalf("/readyz = %d body=%s, want queue probe failure", w.Code, w.Body.String())
	}
}

func TestBootstrapProductionExperimentalQueueWarns(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, driver := range []string{"nsq", "rocketmq"} {
		t.Run(driver, func(t *testing.T) {
			mr := miniredis.RunT(t)
			cfgPath := testConfig(t, mr.Addr())
			logPath := filepath.Join(t.TempDir(), driver+".log")
			qcfg := config.QueueConfig{Driver: driver}
			switch driver {
			case "nsq":
				qcfg.NSQ.NSQD = []string{"127.0.0.1:4150"}
			case "rocketmq":
				qcfg.RocketMQ = config.RocketMQConfig{Endpoint: "127.0.0.1:9876", AccessKey: "ak", SecretKey: "sk"}
			}
			app, err := bootstrap.Bootstrap(bootstrap.Options{
				Name: "experimental-queue", Version: "0.0.0", ConfigPath: cfgPath,
				MailDrivers: productionMailDrivers(),
				SmsDrivers:  productionSmsDrivers(),
				QueueDrivers: []queue.Driver{
					staticQueueDriver{name: driver, q: &probeQueue{}},
				},
				Configure: func(cfg *config.Config) error {
					configureProductionBase(cfg, logPath)
					cfg.Queue = qcfg
					return nil
				},
			})
			if err != nil {
				t.Fatalf("Bootstrap %s: %v", driver, err)
			}
			_ = app
			bootstrap.RunCloseHooks()
			logger.Sync()
			raw, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatalf("read log: %v", err)
			}
			got := string(raw)
			if !strings.Contains(got, "experimental") || !strings.Contains(got, "local real-broker") || !strings.Contains(got, "cross-host") {
				t.Fatalf("production %s log missing updated experimental warning: %q", driver, got)
			}
		})
	}
}

func TestBootstrapAcceptsValidProductionConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	logPath := filepath.Join(t.TempDir(), "app.log")
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		MailDrivers: productionMailDrivers(),
		SmsDrivers:  productionSmsDrivers(),
		Configure: func(cfg *config.Config) error {
			configureProductionBase(cfg, logPath)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap valid production config: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	if app == nil {
		t.Fatal("nil app")
	}
}

func TestBootstrapInvalidConfigLeavesRuntimeEnvUntouched(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldMode := gin.Mode()
	t.Cleanup(func() {
		gin.SetMode(oldMode)
	})
	cases := []struct {
		name   string
		mutate func(string) string
		want   string
	}{
		{
			name: "invalid_session",
			mutate: func(s string) string {
				return s + "\n[session]\nsame_site = \"none\"\nsecure = false\n"
			},
			want: "session.same_site",
		},
		{
			name: "invalid_timezone",
			mutate: func(s string) string {
				return strings.Replace(s, "name = \"test\"", "name = \"test\"\ntimezone = \"Not/A_Zone\"", 1)
			},
			want: "app.timezone",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mr := miniredis.RunT(t)
			cfgPath := testConfig(t, mr.Addr())
			raw, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfgPath, []byte(tc.mutate(string(raw))), 0o644); err != nil {
				t.Fatal(err)
			}
			beforeLocal := time.Local
			gin.SetMode(gin.TestMode)
			_, err = bootstrap.Bootstrap(bootstrap.Options{Name: "test", Version: "0.0.0", ConfigPath: cfgPath})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Bootstrap error = %v, want %q", err, tc.want)
			}
			if time.Local != beforeLocal {
				t.Fatalf("time.Local mutated on config failure: got %q", time.Local)
			}
			if gin.Mode() != gin.TestMode {
				t.Fatalf("gin.Mode mutated on config failure: got %q", gin.Mode())
			}
			if _, statErr := os.Stat(filepath.Join(filepath.Dir(cfgPath), "app.db")); !os.IsNotExist(statErr) {
				t.Fatalf("database file opened before validation failed: %v", statErr)
			}
		})
	}
}

func TestBootstrapConfigureFailureLeavesRuntimeEnvUntouched(t *testing.T) {
	prepareBootstrapGlobals(t)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	prevLogger := logger.L()
	beforeLocal := time.Local
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Configure: func(cfg *config.Config) error {
			cfg.App.Timezone = "Asia/Tokyo"
			return errors.New("configure failed")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "configure failed") {
		t.Fatalf("Bootstrap error = %v, want configure failure", err)
	}
	if time.Local != beforeLocal {
		t.Fatalf("time.Local mutated on Configure failure: got %q", time.Local)
	}
	if gin.Mode() != gin.TestMode {
		t.Fatalf("gin.Mode mutated on Configure failure: got %q", gin.Mode())
	}
	if logger.L() != prevLogger {
		t.Fatal("logger global mutated on Configure failure")
	}
	if database.CurrentEnv() != "previous-env" || database.IDStrategy() != "auto" || database.SnowflakeNodeID() != 37 {
		t.Fatalf("database globals mutated on Configure failure: env=%q strategy=%q node=%d",
			database.CurrentEnv(), database.IDStrategy(), database.SnowflakeNodeID())
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(cfgPath), "app.db")); !os.IsNotExist(err) {
		t.Fatalf("database file opened before Configure failed: %v", err)
	}
}

func TestBootstrapProviderFailureRestoresRuntimeGlobals(t *testing.T) {
	prepareBootstrapGlobals(t)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	prevLogger := logger.L()
	beforeLocal := time.Local
	called := false
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "test", Version: "0.0.0", ConfigPath: cfgPath,
		Providers: []axon.Provider{func(*axon.Application) error {
			called = true
			return errors.New("provider failed")
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "provider failed") {
		t.Fatalf("Bootstrap error = %v, want provider failure", err)
	}
	if !called {
		t.Fatal("provider was not invoked")
	}
	if time.Local != beforeLocal {
		t.Fatalf("time.Local mutated after provider failure: got %q", time.Local)
	}
	if gin.Mode() != gin.TestMode {
		t.Fatalf("gin.Mode not restored after provider failure: got %q", gin.Mode())
	}
	if logger.L() != prevLogger {
		t.Fatal("logger global not restored after provider failure")
	}
	if database.CurrentEnv() != "previous-env" || database.IDStrategy() != "auto" || database.SnowflakeNodeID() != 37 {
		t.Fatalf("database globals not restored after provider failure: env=%q strategy=%q node=%d",
			database.CurrentEnv(), database.IDStrategy(), database.SnowflakeNodeID())
	}
}
