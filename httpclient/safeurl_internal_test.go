package httpclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/config"
)

func TestSafeURLDialPinsDNSResolution(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := u.Port()
	var calls atomic.Int32
	prev := lookupIPAddrs
	lookupIPAddrs = func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host != "rebind.test" {
			return nil, fmt.Errorf("unexpected host %q", host)
		}
		if calls.Add(1) == 1 {
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		}
		// A second lookup (the classic DNS-rebinding window) would resolve to
		// cloud metadata and must never be consulted.
		return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
	}
	t.Cleanup(func() { lookupIPAddrs = prev })

	cfg := config.HttpClientConfig{
		Timeout:         2,
		ConnectTimeout:  1,
		Retry:           0,
		AllowPrivateIPs: true,
		AllowedHosts:    []string{"rebind.test"},
	}
	c := New(cfg, nil)
	var out struct {
		OK bool `json:"ok"`
	}
	if err := c.Get(context.Background(), "http://rebind.test:"+port, &out); err != nil || !out.OK {
		t.Fatalf("pinned dial Get: %+v, %v", out, err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("DNS resolved %d times, want exactly 1 pinned lookup", got)
	}
}

func TestSafeURLBlocksBlockedDNSResolution(t *testing.T) {
	prev := lookupIPAddrs
	lookupIPAddrs = func(_ context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
	}
	t.Cleanup(func() { lookupIPAddrs = prev })

	cfg := config.HttpClientConfig{
		Timeout:        2,
		ConnectTimeout: 1,
		Retry:          0,
		AllowedHosts:   []string{"blocked.test"},
	}
	c := New(cfg, nil)
	err := c.Get(context.Background(), "http://blocked.test/", nil)
	if err == nil || !errors.Is(err, ErrUnsafeURL) || !strings.Contains(err.Error(), "cloud metadata") {
		t.Fatalf("blocked DNS Get err = %v, want cloud metadata ErrUnsafeURL", err)
	}
}

func TestSafeURLWildcardHostAllowlist(t *testing.T) {
	p := newSafePolicy(config.HttpClientConfig{
		AllowedHosts: []string{"*.example.com", "api.other.test"},
	}, time.Second)
	cases := []struct {
		raw string
		ok  bool
	}{
		{"https://a.example.com/x", true},
		{"https://b.a.example.com/x", true},
		{"https://example.com/x", false},
		{"https://api.other.test/x", true},
		{"https://evil.test/x", false},
	}
	for _, tc := range cases {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		err = p.validateURL(u)
		if tc.ok && err != nil {
			t.Fatalf("validateURL(%s) = %v, want allowed", tc.raw, err)
		}
		if !tc.ok && (err == nil || !errors.Is(err, ErrUnsafeURL)) {
			t.Fatalf("validateURL(%s) = %v, want ErrUnsafeURL", tc.raw, err)
		}
	}
}
