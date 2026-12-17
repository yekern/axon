// Package configcheck owns config-only startup safety validation for the
// bootstrap composition root. It must not import the public bootstrap package.
package configcheck

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/sms"
)

// ValidateConfig runs config-only startup safety checks before any resource is
// opened. Production-only checks that depend on abilities not yet implemented
// (crypt/sms/mail — T16/T20/T22) are added alongside those tasks.
func ValidateConfig(cfg *config.Config) error {
	switch cfg.App.Env {
	case "local", "dev", "production":
	default:
		return fmt.Errorf("bootstrap: invalid app.env %q (want local|dev|production)", cfg.App.Env)
	}
	if cfg.App.SnowflakeNode < 0 || cfg.App.SnowflakeNode > 1023 {
		return fmt.Errorf("bootstrap: invalid app.snowflake_node %d (want 0..1023)", cfg.App.SnowflakeNode)
	}
	if cfg.App.Timezone != "" {
		if _, err := time.LoadLocation(cfg.App.Timezone); err != nil {
			return fmt.Errorf("bootstrap: invalid app.timezone %q: %w", cfg.App.Timezone, err)
		}
	}
	for _, o := range cfg.Cors.AllowedOrigins {
		if o == "*" && cfg.Cors.AllowCredentials {
			return errors.New("bootstrap: cors.allowed_origins '*' cannot be combined with allow_credentials=true")
		}
	}
	if cfg.App.Env == "production" && cfg.App.Key == "" {
		return errors.New("bootstrap: app.key is required in production")
	}
	if cfg.App.Env == "production" {
		if !cfg.Session.Secure {
			return errors.New("bootstrap: session.secure must be true in production")
		}
		if !cfg.Cookie.Secure {
			return errors.New("bootstrap: cookie.secure must be true in production")
		}
		if cfg.APIDocs.Enabled {
			return errors.New("bootstrap: api_docs.enabled must be false in production (local/dev only)")
		}
		if err := validateProductionSecurity(cfg); err != nil {
			return err
		}
	}
	if cfg.Server.MaxBodyBytes < 0 {
		return fmt.Errorf("bootstrap: invalid server.max_body_bytes %d (want >= 0)", cfg.Server.MaxBodyBytes)
	}
	if err := cfg.HttpClient.Validate(); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	if cfg.Server.Port < 0 || cfg.Server.Port > 65535 {
		return fmt.Errorf("bootstrap: invalid server.port %d (want 0..65535)", cfg.Server.Port)
	}
	if err := ValidateTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		return err
	}
	if cfg.Cron.Timezone != "" {
		if _, err := time.LoadLocation(cfg.Cron.Timezone); err != nil {
			return fmt.Errorf("bootstrap: invalid cron.timezone %q: %w", cfg.Cron.Timezone, err)
		}
	}
	if err := sms.CheckProduction(&cfg.Sms, cfg.App.Env); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	if err := mail.CheckProduction(&cfg.Mail, cfg.App.Env); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Session.SameSite)) {
	case "", "lax", "strict":
	case "none":
		if !cfg.Session.Secure {
			return errors.New("bootstrap: session.same_site=none requires session.secure=true")
		}
	default:
		return fmt.Errorf("bootstrap: invalid session.same_site %q", cfg.Session.SameSite)
	}
	if cfg.Cookie.MaxAge < 0 {
		return fmt.Errorf("bootstrap: invalid cookie.max_age %d (want >= 0)", cfg.Cookie.MaxAge)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Cookie.SameSite)) {
	case "", "lax", "strict":
	case "none":
		if !cfg.Cookie.Secure {
			return errors.New("bootstrap: cookie.same_site=none requires cookie.secure=true")
		}
	default:
		return fmt.Errorf("bootstrap: invalid cookie.same_site %q", cfg.Cookie.SameSite)
	}
	if err := ValidateAPIDocsConfig(cfg); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	return nil
}

// validateProductionSecurity rejects production configurations that disable
// mandatory request-forgery or outbound TLS protections. Local/dev remain
// unchanged so local tooling and tests can opt out explicitly.
func validateProductionSecurity(cfg *config.Config) error {
	if !cfg.Csrf.Enabled {
		return errors.New("bootstrap: csrf.enabled must be true in production; set [csrf] enabled = true")
	}
	for _, raw := range cfg.Csrf.SafeMethods {
		method := strings.ToUpper(strings.TrimSpace(raw))
		switch method {
		case "GET", "HEAD", "OPTIONS", "TRACE":
		default:
			return fmt.Errorf("bootstrap: csrf.safe_methods contains %q in production; only GET, HEAD, OPTIONS, and TRACE are allowed", raw)
		}
	}
	if cfg.HttpClient.SkipVerify {
		return errors.New("bootstrap: http_client.skip_verify must be false in production; remove skip_verify=true")
	}
	return nil
}

// ValidateTrustedProxies rejects wildcard and all-address entries so a
// misconfigured proxy range cannot let clients spoof ClientIP / rate-limit
// buckets via X-Forwarded-For.
func ValidateTrustedProxies(proxies []string) error {
	for _, raw := range proxies {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			return errors.New("bootstrap: server.trusted_proxies contains an empty entry")
		}
		if entry == "*" {
			return errors.New("bootstrap: server.trusted_proxies wildcard \"*\" is not allowed; configure explicit proxy CIDRs")
		}
		if strings.Contains(entry, "/") {
			_, network, err := net.ParseCIDR(entry)
			if err != nil {
				return fmt.Errorf("bootstrap: invalid server.trusted_proxies entry %q: %w", raw, err)
			}
			if ones, _ := network.Mask.Size(); ones == 0 {
				return fmt.Errorf("bootstrap: server.trusted_proxies entry %q trusts all addresses; configure explicit proxy CIDRs", raw)
			}
			continue
		}
		if net.ParseIP(entry) == nil {
			return fmt.Errorf("bootstrap: invalid server.trusted_proxies entry %q (want IP or CIDR)", raw)
		}
	}
	return nil
}

// ValidateAPIDocsConfig performs config-only checks for api_docs settings.
func ValidateAPIDocsConfig(cfg *config.Config) error {
	if cfg == nil {
		return nil
	}
	if cfg.App.Env == "production" && cfg.APIDocs.Enabled {
		return errors.New("api_docs.enabled must be false in production (local/dev only)")
	}
	if !cfg.APIDocs.Enabled {
		return nil
	}
	specPath := cfg.APIDocs.SpecPath
	docsPath := cfg.APIDocs.Path
	ui := strings.ToLower(strings.TrimSpace(cfg.APIDocs.UI))
	if ui == "" {
		ui = "scalar"
	}
	if !validRoutePath(specPath) {
		return fmt.Errorf("api_docs.spec_path %q must start with '/' and contain no whitespace", cfg.APIDocs.SpecPath)
	}
	switch ui {
	case "scalar":
		if !validRoutePath(docsPath) {
			return fmt.Errorf("api_docs.path %q must start with '/' and contain no whitespace", cfg.APIDocs.Path)
		}
		if docsPath == specPath {
			return errors.New("api_docs.path and api_docs.spec_path must differ")
		}
		jsURL := strings.TrimSpace(cfg.APIDocs.ScalarJSURL)
		if jsURL == "" {
			return errors.New("api_docs.scalar_js_url is required when api_docs.ui=scalar")
		}
		if strings.HasPrefix(jsURL, "//") || strings.Contains(jsURL, "\\") {
			return fmt.Errorf("api_docs.scalar_js_url %q must be a site-local path or http(s) URL", jsURL)
		}
		if !strings.HasPrefix(jsURL, "/") && !strings.HasPrefix(jsURL, "https://") && !strings.HasPrefix(jsURL, "http://") {
			return fmt.Errorf("api_docs.scalar_js_url %q must be a path or http(s) URL", jsURL)
		}
		if strings.ContainsAny(jsURL, " \t\r\n") {
			return errors.New("api_docs.scalar_js_url must not contain whitespace")
		}
	case "none":
	default:
		return fmt.Errorf("api_docs.ui %q is invalid (want scalar|none)", cfg.APIDocs.UI)
	}
	return nil
}

func validRoutePath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.ContainsAny(p, " \t\r\n")
}
