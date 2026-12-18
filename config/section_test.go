package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/config"
)

type paymentRetry struct {
	Max       int `mapstructure:"max"`
	BackoffMS int `mapstructure:"backoff_ms"`
}

type paymentConfig struct {
	Driver     string        `mapstructure:"driver"`
	AppID      string        `mapstructure:"app_id"`
	PrivateKey string        `mapstructure:"private_key"`
	Enabled    bool          `mapstructure:"enabled"`
	Timeout    time.Duration `mapstructure:"timeout"`
	Retry      paymentRetry  `mapstructure:"retry"`
}

func testPaymentSection() *config.Section[paymentConfig] {
	return config.NewSection("payment", paymentConfig{
		Driver:  "log",
		Timeout: 10 * time.Second,
		Retry:   paymentRetry{Max: 3, BackoffMS: 200},
	}).WithValidator(func(p paymentConfig) error {
		if !p.Enabled {
			return nil
		}
		if p.Driver == "" || p.Driver == "log" {
			return errors.New("payment.driver must be configured when enabled")
		}
		if p.AppID == "" || p.PrivateKey == "" {
			return errors.New("payment.app_id and payment.private_key are required when enabled")
		}
		if p.Timeout <= 0 {
			return errors.New("payment.timeout must be positive")
		}
		return nil
	})
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestSectionMergeDefaultsConfigTomlSectionFileAndEnv(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, `
[app]
env = "local"

[payment]
driver = "alipay"
app_id = "from-main"
timeout = "12s"

[payment.retry]
max = 4
`)
	writeFile(t, filepath.Join(dir, "payment.toml"), `
app_id = "from-payment-toml"
private_key = "${PAYMENT_TEST_PRIVATE_KEY}"
enabled = true

[retry]
max = 5
backoff_ms = 300
`)
	t.Setenv("PAYMENT_TEST_PRIVATE_KEY", "secret-placeholder-value")
	t.Setenv("AXON_PAYMENT_DRIVER", "wechat")
	t.Setenv("AXON_PAYMENT_RETRY_MAX", "7")

	section := testPaymentSection()
	cfg, err := config.Load(cfgPath, config.WithSections(section))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer cfg.Close()
	got, err := section.Get(cfg)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Driver != "wechat" {
		t.Fatalf("driver = %q, want env override wechat", got.Driver)
	}
	if got.AppID != "from-payment-toml" {
		t.Fatalf("app_id = %q, want payment.toml override", got.AppID)
	}
	if got.PrivateKey != "secret-placeholder-value" {
		t.Fatalf("private_key = %q, want env placeholder expansion", got.PrivateKey)
	}
	if got.Timeout != 12*time.Second {
		t.Fatalf("timeout = %v, want 12s from config.toml", got.Timeout)
	}
	if !got.Enabled {
		t.Fatal("enabled not loaded from payment.toml")
	}
	if got.Retry.Max != 7 || got.Retry.BackoffMS != 300 {
		t.Fatalf("retry = %+v, want max=7 env, backoff=300 payment.toml", got.Retry)
	}
}

func TestSectionDefaultsAndWrapperTableFile(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, "[app]\nenv = \"local\"\n")

	section := testPaymentSection()
	cfg, err := config.Load(cfgPath, config.WithSections(section))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer cfg.Close()
	got, err := section.Get(cfg)
	if err != nil {
		t.Fatalf("Get defaults: %v", err)
	}
	if got.Driver != "log" || got.Timeout != 10*time.Second || got.Retry.Max != 3 || got.Retry.BackoffMS != 200 || got.Enabled {
		t.Fatalf("defaults = %+v", got)
	}

	// payment.toml may also wrap keys in a single [payment] table.
	dir2 := t.TempDir()
	cfgPath2 := filepath.Join(dir2, "config.toml")
	writeFile(t, cfgPath2, "")
	writeFile(t, filepath.Join(dir2, "payment.toml"), "[payment]\ndriver = \"stripe\"\nenabled = false\n")
	cfg2, err := config.Load(cfgPath2, config.WithSections(section))
	if err != nil {
		t.Fatalf("Load wrapper table: %v", err)
	}
	defer cfg2.Close()
	got2, err := section.Get(cfg2)
	if err != nil {
		t.Fatalf("Get wrapper: %v", err)
	}
	if got2.Driver != "stripe" {
		t.Fatalf("driver = %q, want stripe from [payment] table", got2.Driver)
	}
}

func TestSectionValidationErrors(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, `
[payment]
enabled = true
driver = "alipay"
`)
	_, err := config.Load(cfgPath, config.WithSections(testPaymentSection()))
	if err == nil || !strings.Contains(err.Error(), "app_id") {
		t.Fatalf("validation error = %v, want missing app_id/private_key", err)
	}

	writeFile(t, cfgPath, "[payment]\nunknown_key = \"x\"\n")
	_, err = config.Load(cfgPath, config.WithSections(testPaymentSection()))
	if err == nil || !strings.Contains(err.Error(), "unknown_key") {
		t.Fatalf("unknown key error = %v", err)
	}
}

func TestSectionRegistrationErrors(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, "[app]\nenv = \"local\"\n")

	_, err := config.Load(cfgPath, config.WithSections(config.NewSection("app", struct {
		X string `mapstructure:"x"`
	}{})))
	if err == nil || !strings.Contains(err.Error(), "built-in") {
		t.Fatalf("reserved section error = %v", err)
	}

	_, err = config.Load(cfgPath, config.WithSections(config.NewSection("Bad-Name", struct{}{})))
	if err == nil || !strings.Contains(err.Error(), "invalid section name") {
		t.Fatalf("invalid name error = %v", err)
	}

	a := config.NewSection("payment", struct{}{})
	b := config.NewSection("payment", struct{}{})
	_, err = config.Load(cfgPath, config.WithSections(a, b))
	if err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Fatalf("duplicate section error = %v", err)
	}

	_, err = config.Load(cfgPath, config.WithSections(config.NewSection("payment", "not-a-struct")))
	if err == nil || !strings.Contains(err.Error(), "struct") {
		t.Fatalf("non-struct section error = %v", err)
	}
}

func TestSectionUnknownMainNodeRejected(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, "[paymnet]\ndriver = \"x\"\n")
	_, err := config.Load(cfgPath, config.WithSections(testPaymentSection()))
	if err == nil || !strings.Contains(err.Error(), "unknown section") {
		t.Fatalf("unknown main section error = %v", err)
	}
}

func TestSectionFallbackConfigDirFile(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, "")
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "config", "payment.toml"), "driver = \"paypal\"\n")
	section := testPaymentSection()
	cfg, err := config.Load(cfgPath, config.WithSections(section))
	if err != nil {
		t.Fatalf("Load fallback file: %v", err)
	}
	defer cfg.Close()
	got, err := section.Get(cfg)
	if err != nil || got.Driver != "paypal" {
		t.Fatalf("driver = %q, err=%v", got.Driver, err)
	}
}

func waitSectionChange(t *testing.T, ch <-chan config.SectionChange[paymentConfig]) config.SectionChange[paymentConfig] {
	t.Helper()
	select {
	case c := <-ch:
		return c
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for section change")
		return config.SectionChange[paymentConfig]{}
	}
}

func TestSectionRuntimeSetTempWatchResetClose(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, `
[payment]
driver = "alipay"
app_id = "base-app"
private_key = "base-key"
enabled = true
timeout = "5s"
`)
	section := testPaymentSection()
	cfg, err := config.Load(cfgPath, config.WithSections(section))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer cfg.Close()
	base, err := section.Get(cfg)
	if err != nil || base.Driver != "alipay" || base.Timeout != 5*time.Second {
		t.Fatalf("base = %+v err=%v", base, err)
	}

	changes := make(chan config.SectionChange[paymentConfig], 8)
	cancel, err := section.Watch(cfg, func(c config.SectionChange[paymentConfig]) {
		changes <- c
	})
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	defer cancel()

	persistent := base
	persistent.Driver = "wechat"
	persistent.Timeout = 8 * time.Second
	if err := section.Set(cfg, persistent); err != nil {
		t.Fatalf("Set: %v", err)
	}
	ch := waitSectionChange(t, changes)
	if ch.Old.Driver != "alipay" || ch.New.Driver != "wechat" || ch.OldSource != config.SectionSourceConfig || ch.NewSource != config.SectionSourceRuntime {
		t.Fatalf("persistent change = %+v", ch)
	}
	got, _ := section.Get(cfg)
	if got.Driver != "wechat" || got.Timeout != 8*time.Second {
		t.Fatalf("after Set = %+v", got)
	}

	// Invalid runtime value must not change state or emit an event.
	bad := persistent
	bad.Driver = "log"
	if err := section.Set(cfg, bad); err == nil {
		t.Fatal("invalid runtime payment accepted")
	}
	got, _ = section.Get(cfg)
	if got.Driver != "wechat" {
		t.Fatalf("invalid Set changed value = %+v", got)
	}

	temp := persistent
	temp.Driver = "stripe"
	temp.Timeout = 2 * time.Second
	if err := section.SetTemp(cfg, temp, 30*time.Millisecond); err != nil {
		t.Fatalf("SetTemp: %v", err)
	}
	ch = waitSectionChange(t, changes)
	if ch.New.Driver != "stripe" || ch.NewSource != config.SectionSourceTemp || ch.NewExpiresAt.IsZero() {
		t.Fatalf("temp change = %+v", ch)
	}
	got, _ = section.Get(cfg)
	if got.Driver != "stripe" {
		t.Fatalf("temp value not active: %+v", got)
	}
	// Automatic TTL expiry falls back to the persistent runtime override.
	ch = waitSectionChange(t, changes)
	if ch.New.Driver != "wechat" || ch.NewSource != config.SectionSourceRuntime {
		t.Fatalf("expiry fallback change = %+v", ch)
	}
	got, _ = section.Get(cfg)
	if got.Driver != "wechat" {
		t.Fatalf("after expiry = %+v", got)
	}

	if err := section.Reset(cfg); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	ch = waitSectionChange(t, changes)
	if ch.New.Driver != "alipay" || ch.NewSource != config.SectionSourceConfig {
		t.Fatalf("reset change = %+v", ch)
	}
	got, _ = section.Get(cfg)
	if got.Driver != "alipay" || got.Timeout != 5*time.Second {
		t.Fatalf("after Reset = %+v", got)
	}

	// Cancel stops further callbacks; panic in one watcher does not block others.
	cancel()
	if err := section.Set(cfg, persistent); err != nil {
		t.Fatalf("Set after cancel: %v", err)
	}
	select {
	case c := <-changes:
		t.Fatalf("cancelled watcher received %+v", c)
	case <-time.After(50 * time.Millisecond):
	}

	cfg.Close()
	if err := section.Set(cfg, persistent); err == nil {
		t.Fatal("Set after Close should fail")
	}
	if _, err := section.Get(cfg); err != nil {
		t.Fatalf("Get after Close should still read snapshot: %v", err)
	}
}

func TestSectionCloseBoundedWithBlockedWatcher(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, "")
	section := testPaymentSection()
	cfg, err := config.Load(cfgPath, config.WithSections(section))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var calls atomic.Int32
	cancel, err := section.Watch(cfg, func(config.SectionChange[paymentConfig]) {
		calls.Add(1)
		startOnce.Do(func() { close(started) })
		<-release
	})
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	defer cancel()
	if err := section.Set(cfg, paymentConfig{Driver: "wechat"}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("watcher did not start")
	}
	start := time.Now()
	cfg.Close()
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("Config.Close waited %v for blocked watcher, want bounded", elapsed)
	}
	close(release)
	time.Sleep(30 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("watcher calls after Close = %d, want 1", got)
	}
	cfg.Close()
}

func TestSectionWatchPanicIsolationAndOrder(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, "")
	section := testPaymentSection()
	cfg, err := config.Load(cfgPath, config.WithSections(section))
	if err != nil {
		t.Fatal(err)
	}
	defer cfg.Close()

	good := make(chan uint64, 4)
	if _, err := section.Watch(cfg, func(config.SectionChange[paymentConfig]) { panic("boom") }); err != nil {
		t.Fatal(err)
	}
	if _, err := section.Watch(cfg, func(c config.SectionChange[paymentConfig]) { good <- c.Version }); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		v := paymentConfig{Driver: "wechat", AppID: "a", PrivateKey: "k", Enabled: true, Timeout: time.Second, Retry: paymentRetry{Max: i + 1}}
		if err := section.Set(cfg, v); err != nil {
			t.Fatal(err)
		}
	}
	prev := uint64(0)
	for i := 0; i < 3; i++ {
		select {
		case v := <-good:
			if v <= prev {
				t.Fatalf("watcher versions not ordered: %d then %d", prev, v)
			}
			prev = v
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for good watcher")
		}
	}
}

func TestSectionGetUnregistered(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, "")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	defer cfg.Close()
	if _, err := testPaymentSection().Get(cfg); err == nil {
		t.Fatal("Get unregistered section should fail")
	}
	if err := testPaymentSection().Set(cfg, paymentConfig{}); err == nil {
		t.Fatal("Set unregistered section should fail")
	}
}

type advBase struct {
	Region string `mapstructure:"region"`
}

type advSquash struct {
	Extra string `mapstructure:"extra"`
}

type advConfig struct {
	advBase
	Driver     string            `mapstructure:"driver"`
	ExtraGroup advSquash         `mapstructure:",squash"`
	Headers    map[string]string `mapstructure:"headers"`
}

func TestSectionPreservesMapKeysAndSquashFields(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, `
[app]
env = "local"

[adv]
driver = "stripe"
region = "cn"
extra = "yes"

[adv.headers]
Authorization = "Bearer file"
X-Custom = "custom"
`)
	section := config.NewSection("adv", advConfig{
		advBase:    advBase{Region: "default-region"},
		Driver:     "log",
		ExtraGroup: advSquash{Extra: "no"},
		Headers: map[string]string{
			"X-Api-Key":     "default-key",
			"Authorization": "Bearer default",
		},
	})
	cfg, err := config.Load(cfgPath, config.WithSections(section))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer cfg.Close()
	got, err := section.Get(cfg)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Region != "cn" || got.ExtraGroup.Extra != "yes" || got.Driver != "stripe" {
		t.Fatalf("squash/embedded fields = %+v", got)
	}
	wantHeaders := map[string]string{
		"X-Api-Key":     "default-key",
		"Authorization": "Bearer file",
		"X-Custom":      "custom",
	}
	if len(got.Headers) != len(wantHeaders) {
		t.Fatalf("headers = %#v, want %#v", got.Headers, wantHeaders)
	}
	for k, want := range wantHeaders {
		if got.Headers[k] != want {
			t.Fatalf("header %q = %q, want %q (all=%#v)", k, got.Headers[k], want, got.Headers)
		}
	}
}

type emptyMapSectionConfig struct {
	Driver  string            `mapstructure:"driver"`
	Headers map[string]string `mapstructure:"headers"`
}

func TestSectionEmptyMapEnvRejectedAndTomlKeysPreserved(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, `
[app]
env = "local"

[extras]
headers.Authorization = "Bearer file"
`)
	section := config.NewSection("extras", emptyMapSectionConfig{
		Driver:  "default-driver",
		Headers: map[string]string{},
	})

	t.Run("toml map key preserved and scalar env applies", func(t *testing.T) {
		t.Setenv("AXON_EXTRAS_DRIVER", "env-driver")
		cfg, err := config.Load(cfgPath, config.WithSections(section))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		defer cfg.Close()
		got, err := section.Get(cfg)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.Driver != "env-driver" {
			t.Fatalf("driver = %q, want env override", got.Driver)
		}
		if got.Headers["Authorization"] != "Bearer file" {
			t.Fatalf("dynamic TOML map key not preserved: %#v", got.Headers)
		}
	})

	t.Run("empty map env override rejected explicitly", func(t *testing.T) {
		t.Setenv("AXON_EXTRAS_HEADERS_AUTHORIZATION", "Bearer env")
		_, err := config.Load(cfgPath, config.WithSections(section))
		if err == nil {
			t.Fatal("Load should reject env override for dynamic/empty map field")
		}
		for _, want := range []string{"AXON_EXTRAS_HEADERS_AUTHORIZATION", "section \"extras\"", "map/dynamic"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %v, want %q", err, want)
			}
		}
	})
}

func TestLoadRejectsUnknownSectionEvenWithoutRegisteredSections(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeFile(t, cfgPath, "[paymnet]\ndriver = \"x\"\n")
	_, err := config.Load(cfgPath)
	if err == nil || !strings.Contains(err.Error(), "unknown section") {
		t.Fatalf("unknown section without specs error = %v", err)
	}
}
