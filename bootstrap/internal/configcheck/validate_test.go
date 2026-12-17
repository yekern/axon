package configcheck

import (
	"strings"
	"testing"

	"github.com/yekern/axon/config"
)

func TestValidateTrustedProxies(t *testing.T) {
	cases := []struct {
		name    string
		proxies []string
		want    string
	}{
		{"empty", []string{""}, "empty entry"},
		{"wildcard", []string{"*"}, "wildcard"},
		{"all cidr", []string{"0.0.0.0/0"}, "all addresses"},
		{"bad cidr", []string{"10.0.0.0/99"}, "invalid"},
		{"bad ip", []string{"not-an-ip"}, "want IP or CIDR"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTrustedProxies(tc.proxies)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidateTrustedProxies(%v) = %v, want substring %q", tc.proxies, err, tc.want)
			}
		})
	}
	if err := ValidateTrustedProxies([]string{"127.0.0.1", "10.0.0.0/8", "::1"}); err != nil {
		t.Fatalf("valid proxies rejected: %v", err)
	}
}

func TestValidateAPIDocsConfig(t *testing.T) {
	cfg := func() *config.Config {
		return &config.Config{
			App: config.AppConfig{Env: "local"},
			APIDocs: config.APIDocsConfig{
				Enabled: true, Path: "/docs", SpecPath: "/openapi.json",
				UI: "scalar", ScalarJSURL: "/scalar.js",
			},
		}
	}
	if err := ValidateAPIDocsConfig(cfg()); err != nil {
		t.Fatalf("valid API docs rejected: %v", err)
	}
	prod := cfg()
	prod.App.Env = "production"
	if err := ValidateAPIDocsConfig(prod); err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("production API docs err = %v", err)
	}
	badPath := cfg()
	badPath.APIDocs.Path = "docs"
	if err := ValidateAPIDocsConfig(badPath); err == nil || !strings.Contains(err.Error(), "must start with '/'") {
		t.Fatalf("bad path err = %v", err)
	}
	samePath := cfg()
	samePath.APIDocs.Path = samePath.APIDocs.SpecPath
	if err := ValidateAPIDocsConfig(samePath); err == nil || !strings.Contains(err.Error(), "must differ") {
		t.Fatalf("same path err = %v", err)
	}
	badUI := cfg()
	badUI.APIDocs.UI = "swagger"
	if err := ValidateAPIDocsConfig(badUI); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("bad ui err = %v", err)
	}
}

func TestValidateConfigProductionGuards(t *testing.T) {
	if err := ValidateConfig(&config.Config{}); err == nil || !strings.Contains(err.Error(), "invalid app.env") {
		t.Fatalf("invalid env err = %v", err)
	}
	local := &config.Config{
		App:        config.AppConfig{Env: "local"},
		Server:     config.ServerConfig{Port: 8080},
		HttpClient: config.HttpClientConfig{MaxResponseBytes: 1024},
	}
	if err := ValidateConfig(local); err != nil {
		t.Fatalf("valid local config rejected: %v", err)
	}
	prod := &config.Config{
		App:        config.AppConfig{Env: "production"},
		Server:     config.ServerConfig{Port: 8080},
		HttpClient: config.HttpClientConfig{MaxResponseBytes: 1024},
		Session:    config.SessionConfig{Secure: true},
		Cookie:     config.CookieConfig{Secure: true},
		Sms:        config.SmsConfig{Driver: "aliyun"},
		Mail:       config.MailConfig{Driver: "aliyun"},
	}
	if err := ValidateConfig(prod); err == nil || !strings.Contains(err.Error(), "app.key is required") {
		t.Fatalf("production missing key err = %v", err)
	}
	prod.App.Key = "key"
	prod.Session.Secure = false
	if err := ValidateConfig(prod); err == nil || !strings.Contains(err.Error(), "session.secure") {
		t.Fatalf("production session guard err = %v", err)
	}
}
