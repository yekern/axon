package sms_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/sms"
)

func initTestLogger(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	if err := logger.Init(config.LogConfig{
		Level:  "info",
		Format: "json",
		Output: "file",
		File:   config.LogFileConfig{Path: path, MaxSize: 10, MaxAge: 1, MaxBackups: 1},
	}); err != nil {
		t.Fatalf("logger.Init: %v", err)
	}
	t.Cleanup(func() {
		logger.Sync()
		_ = logger.Init(config.LogConfig{Level: "error", Format: "console", Output: "stdout"})
	})
	return path
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	return string(b)
}

func TestLog(t *testing.T) {
	path := initTestLogger(t)
	ctx := context.Background()

	s, err := sms.New(&config.SmsConfig{Driver: "log", DefaultSign: "【Axon】"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := s.Send(ctx, sms.SendRequest{
		Phones:     []string{"13800000000", "13900000000"},
		TemplateID: "SMS_001",
		Params:     []string{"1234", "5"},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res == nil || res.Success != 2 || res.Fail != 0 {
		t.Fatalf("result = %+v, want success 2 fail 0", res)
	}

	// Explicit sign + ParamsMap also flow through the unified logger.
	res, err = s.Send(ctx, sms.SendRequest{
		Phones:     []string{"13700000000"},
		Sign:       "【Override】",
		TemplateID: "SMS_002",
		ParamsMap:  map[string]string{"code": "4321"},
	})
	if err != nil {
		t.Fatalf("Send map: %v", err)
	}
	if res.Success != 1 {
		t.Fatalf("success = %d, want 1", res.Success)
	}

	logger.Sync()
	got := readLog(t, path)
	for _, want := range []string{"13800000000", "13900000000", "【Axon】", "SMS_001", "1234", "【Override】", "SMS_002", "4321"} {
		if !strings.Contains(got, want) {
			t.Errorf("log missing %q:\n%s", want, got)
		}
	}

	// No recipients is an error.
	if _, err := s.Send(ctx, sms.SendRequest{TemplateID: "SMS_003"}); err == nil {
		t.Fatal("empty phones should error")
	}

	// Empty driver name defaults to the built-in log driver.
	if _, err := sms.New(&config.SmsConfig{}); err != nil {
		t.Fatalf("default driver: %v", err)
	}
	// Driver matching is case-insensitive.
	if _, err := sms.New(&config.SmsConfig{Driver: " LOG "}); err != nil {
		t.Fatalf("case-insensitive driver: %v", err)
	}
}

type fakeSender struct{ name string }

func (s fakeSender) Send(_ context.Context, req sms.SendRequest) (*sms.SendResult, error) {
	return &sms.SendResult{BizID: s.name, Success: len(req.Phones)}, nil
}

type fakeDriver struct {
	name      string
	openedCfg *config.SmsConfig
}

func (d *fakeDriver) Name() string { return d.name }
func (d *fakeDriver) Open(cfg *config.SmsConfig) (sms.Sender, error) {
	d.openedCfg = cfg
	return fakeSender{name: d.name}, nil
}

func TestRegistry(t *testing.T) {
	if _, err := sms.New(nil); err == nil {
		t.Fatal("nil config should error")
	}
	if _, err := sms.New(&config.SmsConfig{Driver: "nope"}); err == nil {
		t.Fatal("unknown driver should error")
	}

	// Custom driver injection.
	cfg := &config.SmsConfig{Driver: "custom", DefaultSign: "【X】"}
	drv := &fakeDriver{name: "custom"}
	s, err := sms.New(cfg, drv)
	if err != nil {
		t.Fatalf("New custom: %v", err)
	}
	if drv.openedCfg != cfg {
		t.Fatal("custom driver did not receive the config")
	}
	res, err := s.Send(context.Background(), sms.SendRequest{Phones: []string{"1"}})
	if err != nil || res.BizID != "custom" || res.Success != 1 {
		t.Fatalf("custom send = %+v, %v", res, err)
	}

	// A custom driver with a built-in name overrides the built-in.
	override := &fakeDriver{name: "log"}
	s, err = sms.New(&config.SmsConfig{Driver: "log"}, override)
	if err != nil {
		t.Fatalf("New override: %v", err)
	}
	res, err = s.Send(context.Background(), sms.SendRequest{Phones: []string{"1"}})
	if err != nil || res.BizID != "log" {
		t.Fatalf("override not applied: %+v, %v", res, err)
	}

	// Custom driver names match case-insensitively.
	mixed := &fakeDriver{name: "MyVendor"}
	s, err = sms.New(&config.SmsConfig{Driver: "myvendor"}, mixed)
	if err != nil {
		t.Fatalf("mixed-case custom driver: %v", err)
	}
	res, err = s.Send(context.Background(), sms.SendRequest{Phones: []string{"1"}})
	if err != nil || res.BizID != "MyVendor" {
		t.Fatalf("mixed-case driver result = %+v, %v", res, err)
	}
}

func TestProdRejectLog(t *testing.T) {
	if err := sms.CheckProduction(&config.SmsConfig{Driver: "log"}, "local"); err != nil {
		t.Fatalf("local log should be allowed: %v", err)
	}
	for _, driver := range []string{"log", "", " LOG "} {
		if err := sms.CheckProduction(&config.SmsConfig{Driver: driver}, "production"); err == nil {
			t.Errorf("production %q driver should be rejected", driver)
		}
	}
	if err := sms.CheckProduction(&config.SmsConfig{Driver: "aliyun"}, "production"); err != nil {
		t.Fatalf("production aliyun should pass: %v", err)
	}
	if err := sms.CheckProduction(nil, "production"); err != nil {
		t.Fatalf("nil config: %v", err)
	}
}
