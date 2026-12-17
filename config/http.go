package config

import (
	"fmt"
	"net"
	"strings"
)

// HttpClientConfig holds the outbound HTTP client settings.
type HttpClientConfig struct {
	Timeout          int      `mapstructure:"timeout"`
	ConnectTimeout   int      `mapstructure:"connect_timeout"`
	Retry            int      `mapstructure:"retry"`
	RetryWait        string   `mapstructure:"retry_wait"`
	RetryMaxWait     string   `mapstructure:"retry_max_wait"`
	MaxIdleConns     int      `mapstructure:"max_idle_conns"`
	MaxIdlePerHost   int      `mapstructure:"max_idle_conns_per_host"`
	MaxResponseBytes int64    `mapstructure:"max_response_bytes"` // hard cap on response bodies; <=0 rejected
	AllowedSchemes   []string `mapstructure:"allowed_schemes"`    // default http,https
	AllowedHosts     []string `mapstructure:"allowed_hosts"`      // empty = any host (subject to IP policy); exact or *.suffix
	AllowPrivateIPs  bool     `mapstructure:"allow_private_ips"`  // explicit trusted-internal opt-in; cloud metadata stays blocked
	MaxRedirects     int      `mapstructure:"max_redirects"`      // 0 uses default 10; negative rejected
	SkipVerify       bool     `mapstructure:"skip_verify"`
}

// Validate rejects unsafe/invalid HTTP client configuration. max_response_bytes
// is a hard response-body cap and must be positive (the default is 10 MiB).
func (c HttpClientConfig) Validate() error {
	if c.MaxResponseBytes <= 0 {
		return fmt.Errorf("http_client.max_response_bytes must be positive, got %d", c.MaxResponseBytes)
	}
	if c.MaxRedirects < 0 {
		return fmt.Errorf("http_client.max_redirects must be >= 0, got %d", c.MaxRedirects)
	}
	for _, raw := range c.AllowedSchemes {
		scheme := strings.ToLower(strings.TrimSpace(raw))
		if scheme != "http" && scheme != "https" {
			return fmt.Errorf("http_client.allowed_schemes contains unsupported scheme %q (want http|https)", raw)
		}
	}
	for _, raw := range c.AllowedHosts {
		host := strings.ToLower(strings.TrimSpace(raw))
		if host == "" {
			return fmt.Errorf("http_client.allowed_hosts contains an empty host")
		}
		if host == "*" || strings.Contains(host, "://") || strings.ContainsAny(host, "/?#@ \t\r\n") {
			return fmt.Errorf("http_client.allowed_hosts contains invalid host %q", raw)
		}
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
		if strings.HasPrefix(host, "*.") {
			if len(host) <= 2 || strings.Contains(host[2:], "*") || strings.Contains(host[2:], ":") {
				return fmt.Errorf("http_client.allowed_hosts contains invalid wildcard host %q", raw)
			}
			continue
		}
		if strings.Contains(host, "*") {
			return fmt.Errorf("http_client.allowed_hosts contains invalid host %q", raw)
		}
		if net.ParseIP(strings.TrimSuffix(host, ".")) == nil && strings.Contains(host, ":") {
			return fmt.Errorf("http_client.allowed_hosts contains invalid host %q (do not include a port)", raw)
		}
	}
	return nil
}

// CorsConfig holds the CORS middleware settings.
type CorsConfig struct {
	AllowedOrigins   []string `mapstructure:"allowed_origins"`
	AllowedMethods   []string `mapstructure:"allowed_methods"`
	AllowedHeaders   []string `mapstructure:"allowed_headers"`
	ExposedHeaders   []string `mapstructure:"exposed_headers"`
	AllowCredentials bool     `mapstructure:"allow_credentials"`
	MaxAge           int      `mapstructure:"max_age"`
}

// RateLimitConfig holds the rate-limit middleware settings.
type RateLimitConfig struct {
	Enabled    bool   `mapstructure:"enabled"`
	Driver     string `mapstructure:"driver"` // memory|redis
	Requests   int    `mapstructure:"requests"`
	Window     string `mapstructure:"window"`
	KeyBy      string `mapstructure:"key_by"` // ip|user|ip+user
	TrustProxy bool   `mapstructure:"trust_proxy"`
}
