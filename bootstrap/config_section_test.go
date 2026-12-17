package bootstrap_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
)

type appPayConfig struct {
	Driver  string        `mapstructure:"driver"`
	APIKey  string        `mapstructure:"api_key"`
	Timeout time.Duration `mapstructure:"timeout"`
	Enabled bool          `mapstructure:"enabled"`
}

func TestBootstrapMergesConfigSections(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	if err := os.WriteFile(cfgPath, []byte(mustRead(t, cfgPath)+"\n[payment]\ndriver = \"alipay\"\ntimeout = \"6s\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(cfgPath), "payment.toml"), []byte(`
driver = "stripe"
api_key = "${PAY_TEST_KEY}"
timeout = "9s"
enabled = true
`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PAY_TEST_KEY", "sk_test_value")
	section := config.NewSection("payment", appPayConfig{
		Driver:  "log",
		Timeout: 5 * time.Second,
	}).WithValidator(func(p appPayConfig) error {
		if p.Enabled && p.APIKey == "" {
			return errors.New("api_key required when enabled")
		}
		return nil
	})

	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:           "test",
		Version:        "0.0.0",
		ConfigPath:     cfgPath,
		ConfigSections: []config.SectionSpec{section},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	defer bootstrap.RunCloseHooks()
	got, err := section.Get(app.Config())
	if err != nil {
		t.Fatalf("section.Get: %v", err)
	}
	if got.Driver != "stripe" || got.APIKey != "sk_test_value" || got.Timeout != 9*time.Second || !got.Enabled {
		t.Fatalf("merged section = %+v", got)
	}
	if err := section.SetTemp(app.Config(), appPayConfig{Driver: "wechat", Enabled: true, APIKey: "k", Timeout: time.Second}, 50*time.Millisecond); err != nil {
		t.Fatalf("SetTemp: %v", err)
	}
	got, _ = section.Get(app.Config())
	if got.Driver != "wechat" {
		t.Fatalf("runtime override = %+v", got)
	}
	bootstrap.RunCloseHooks()
	if _, err := section.Get(app.Config()); err != nil {
		t.Fatalf("Get after shutdown: %v", err)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestBootstrapConfigSectionErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	if err := os.WriteFile(cfgPath, []byte(mustRead(t, cfgPath)+"\n[paymnet]\ndriver = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	section := config.NewSection("payment", appPayConfig{Driver: "log", Timeout: time.Second})
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:           "test",
		ConfigPath:     cfgPath,
		ConfigSections: []config.SectionSpec{section},
	})
	if err == nil || !strings.Contains(err.Error(), "unknown section") {
		t.Fatalf("unknown section bootstrap error = %v", err)
	}
}

func TestBootstrapClosesConfigSectionsOnEarlyConfigureFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	section := config.NewSection("payment", appPayConfig{Driver: "log", Timeout: time.Second})
	var captured *config.Config
	_, err := bootstrap.Bootstrap(bootstrap.Options{
		Name:           "test",
		ConfigPath:     cfgPath,
		ConfigSections: []config.SectionSpec{section},
		Configure: func(cfg *config.Config) error {
			captured = cfg
			if _, err := section.Watch(cfg, func(config.SectionChange[appPayConfig]) {}); err != nil {
				return err
			}
			if err := section.SetTemp(cfg, appPayConfig{Driver: "stripe", Timeout: time.Second}, time.Hour); err != nil {
				return err
			}
			return errors.New("configure failed")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "configure failed") {
		t.Fatalf("Bootstrap error = %v", err)
	}
	if captured == nil {
		t.Fatal("Configure did not receive config")
	}
	if err := section.Set(captured, appPayConfig{Driver: "log", Timeout: time.Second}); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("section store was not closed on early failure: %v", err)
	}
}
