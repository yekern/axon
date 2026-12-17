package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/router"
)

func TestTrustProxy(t *testing.T) {
	cfg := config.RateLimitConfig{Enabled: true, Driver: "memory", Requests: 1, Window: "1m", KeyBy: "ip", TrustProxy: true}
	r := router.NewRouter("")
	if err := r.SetTrustedProxies([]string{"10.0.0.0/8"}); err != nil {
		t.Fatal(err)
	}
	rl, err := RateLimit(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Use(rl)
	r.GET("/x", func(c *router.Context) { c.Success("ok") })
	h := r.Handler()

	// Trusted proxy: leftmost forged entries are ignored; the rightmost
	// untrusted hop (real client) identifies the bucket.
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.1:5555"
	req.Header.Set("X-Forwarded-For", "1.1.1.1, 203.0.113.9")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("first request = %d, want 200", w.Code)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/x", nil)
	req2.RemoteAddr = "10.0.0.2:5555"
	req2.Header.Set("X-Forwarded-For", "2.2.2.2, 203.0.113.9")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req2)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("spoofed XFF got status %d, want 429 (same real client bucket)", w.Code)
	}
}

func TestRemoteHost(t *testing.T) {
	if got := remoteHost("1.2.3.4:1234"); got != "1.2.3.4" {
		t.Fatalf("remoteHost = %q", got)
	}
	if got := remoteHost("1.2.3.4"); got != "1.2.3.4" {
		t.Fatalf("remoteHost bare = %q", got)
	}
}

type failingLimiter struct{}

func (failingLimiter) allow(context.Context, string) (bool, int, error) {
	return false, 0, errors.New("redis unavailable")
}

func TestRateLimitBackendErrorFailsClosed(t *testing.T) {
	cfg := config.RateLimitConfig{Enabled: true, Driver: "memory", Requests: 5, Window: "1m", KeyBy: "ip"}
	rl, err := NewRateLimiter(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	rl.l = failingLimiter{}
	r := router.NewRouter("")
	r.Use(rl.Middleware())
	r.GET("/x", func(c *router.Context) { c.Success("ok") })
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("backend error status = %d, want 503 (body=%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"code":10000`) {
		t.Fatalf("backend error body = %q, want internal error code", w.Body.String())
	}
}

func TestKeyByTenantAndGuardIsolation(t *testing.T) {
	cfg := config.RateLimitConfig{KeyBy: "user"}
	base := rateLimitKeyFor(cfg, "1.2.3.4", "u1", "default", "tenant-a")
	if same := rateLimitKeyFor(cfg, "1.2.3.4", "u1", "default", "tenant-a"); same != base {
		t.Fatalf("same identity key changed: %q vs %q", base, same)
	}
	if other := rateLimitKeyFor(cfg, "1.2.3.4", "u1", "default", "tenant-b"); other == base {
		t.Fatalf("tenant-b shared user bucket: %q", other)
	}
	if other := rateLimitKeyFor(cfg, "1.2.3.4", "u1", "admin", "tenant-a"); other == base {
		t.Fatalf("admin guard shared default guard bucket: %q", other)
	}
	if got := rateLimitKeyFor(cfg, "1.2.3.4", "", "", ""); got != "ip:1.2.3.4" {
		t.Fatalf("anonymous user key = %q", got)
	}
	cfg.KeyBy = "ip+user"
	base = rateLimitKeyFor(cfg, "1.2.3.4", "u1", "default", "tenant-a")
	if other := rateLimitKeyFor(cfg, "1.2.3.4", "u1", "default", "tenant-b"); other == base {
		t.Fatalf("ip+user tenant-b shared bucket: %q", other)
	}
}

func TestKeyBy(t *testing.T) {
	if got := rateLimitKey(config.RateLimitConfig{KeyBy: "ip"}, "1.2.3.4", "u1"); got != "ip:1.2.3.4" {
		t.Fatalf("ip key = %q", got)
	}
	if got := rateLimitKey(config.RateLimitConfig{KeyBy: "user"}, "1.2.3.4", "u1"); got != "user:u1" {
		t.Fatalf("user key = %q", got)
	}
	if got := rateLimitKey(config.RateLimitConfig{KeyBy: "ip+user"}, "1.2.3.4", "u1"); got != "ip:1.2.3.4:user:u1" {
		t.Fatalf("ip+user key = %q", got)
	}
	// default (empty) → ip
	if got := rateLimitKey(config.RateLimitConfig{}, "1.2.3.4", "u1"); got != "ip:1.2.3.4" {
		t.Fatalf("default key = %q", got)
	}
}
