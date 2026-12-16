package middleware

import (
	"net/http"
	"testing"

	"github.com/yekern/axon/config"
)

func TestTrustProxy(t *testing.T) {
	h := http.Header{"X-Forwarded-For": {"9.9.9.9, 8.8.8.8"}}
	// trust proxy → first XFF
	if got := clientIPFrom("1.2.3.4:1234", h, true); got != "9.9.9.9" {
		t.Fatalf("trust proxy IP = %q", got)
	}
	// no trust → remote addr (port stripped)
	if got := clientIPFrom("1.2.3.4:1234", h, false); got != "1.2.3.4" {
		t.Fatalf("no-trust IP = %q", got)
	}
	// trust proxy, no XFF → fall back to remote addr
	if got := clientIPFrom("1.2.3.4:1234", http.Header{}, true); got != "1.2.3.4" {
		t.Fatalf("trust fallback IP = %q", got)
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
