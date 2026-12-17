package httpclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yekern/axon/config"
)

const defaultMaxRedirects = 10

// ErrUnsafeURL is returned when a request or redirect target is rejected by the
// SafeURL policy (unsupported scheme, disallowed host, blocked destination IP,
// unsafe redirect or DNS failure).
var ErrUnsafeURL = errors.New("httpclient: unsafe URL blocked")

// lookupIPAddrs resolves hostnames for SafeURL dialing. It is a package
// variable so internal tests can exercise DNS-rebinding scenarios without
// touching system DNS.
var lookupIPAddrs = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

type safePolicy struct {
	schemes         map[string]struct{}
	allowedHosts    []string
	allowPrivateIPs bool
	maxRedirects    int
	dialer          *net.Dialer
}

func newSafePolicy(cfg config.HttpClientConfig, connectTimeout time.Duration) *safePolicy {
	schemes := make(map[string]struct{}, 2)
	if len(cfg.AllowedSchemes) == 0 {
		schemes["http"] = struct{}{}
		schemes["https"] = struct{}{}
	} else {
		for _, raw := range cfg.AllowedSchemes {
			switch strings.ToLower(strings.TrimSpace(raw)) {
			case "http":
				schemes["http"] = struct{}{}
			case "https":
				schemes["https"] = struct{}{}
			}
		}
	}
	hosts := make([]string, 0, len(cfg.AllowedHosts))
	for _, raw := range cfg.AllowedHosts {
		hosts = append(hosts, normalizeHost(raw))
	}
	maxRedirects := cfg.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = defaultMaxRedirects
	}
	return &safePolicy{
		schemes:         schemes,
		allowedHosts:    hosts,
		allowPrivateIPs: cfg.AllowPrivateIPs,
		maxRedirects:    maxRedirects,
		dialer: &net.Dialer{
			Timeout:   connectTimeout,
			KeepAlive: 30 * time.Second,
		},
	}
}

func normalizeHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	return strings.TrimSuffix(h, ".")
}

func (p *safePolicy) hostAllowed(host string) bool {
	if len(p.allowedHosts) == 0 {
		return true
	}
	h := normalizeHost(host)
	for _, pattern := range p.allowedHosts {
		if strings.HasPrefix(pattern, "*.") {
			suffix := pattern[1:] // ".example.com"
			if strings.HasSuffix(h, suffix) && len(h) > len(suffix) {
				return true
			}
			continue
		}
		if h == pattern {
			return true
		}
	}
	return false
}

func (p *safePolicy) validateURL(u *url.URL) error {
	if u == nil || strings.TrimSpace(u.Scheme) == "" || strings.TrimSpace(u.Host) == "" {
		return fmt.Errorf("%w: URL must include a scheme and host", ErrUnsafeURL)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if _, ok := p.schemes[scheme]; !ok {
		return fmt.Errorf("%w: scheme %q is not allowed", ErrUnsafeURL, u.Scheme)
	}
	host := normalizeHost(u.Hostname())
	if host == "" {
		return fmt.Errorf("%w: URL host is empty", ErrUnsafeURL)
	}
	if !p.hostAllowed(host) {
		return fmt.Errorf("%w: host %q is not in allowed_hosts", ErrUnsafeURL, host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if err := p.validateIP(ip); err != nil {
			return err
		}
	}
	return nil
}

func isCloudMetadataIP(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4.Equal(net.IPv4(169, 254, 169, 254)),
			v4.Equal(net.IPv4(169, 254, 170, 2)),
			v4.Equal(net.IPv4(169, 254, 169, 253)),
			v4.Equal(net.IPv4(100, 100, 100, 200)):
			return true
		}
		return false
	}
	for _, raw := range []string{"fd00:ec2::254", "fe80::a9fe:a9fe"} {
		if target := net.ParseIP(raw); target != nil && ip.Equal(target) {
			return true
		}
	}
	return false
}

// blockedIPReason classifies non-public addresses. Cloud metadata is handled
// separately and is blocked even when allow_private_ips is explicitly enabled.
func blockedIPReason(ip net.IP) string {
	if ip == nil {
		return "invalid"
	}
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4[0] == 0:
			return "unspecified"
		case v4.IsLoopback():
			return "loopback"
		case v4.IsPrivate():
			return "private"
		case v4.IsMulticast():
			return "multicast"
		case v4.IsLinkLocalUnicast(), v4.IsLinkLocalMulticast():
			return "link-local"
		case v4.IsUnspecified():
			return "unspecified"
		case v4[0] == 100 && v4[1]&0xc0 == 64: // 100.64.0.0/10 carrier-grade NAT (incl. some metadata)
			return "carrier-grade NAT"
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0: // 192.0.0.0/24 IETF protocol assignments
			return "reserved"
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19): // 198.18.0.0/15 benchmarking
			return "benchmark"
		case v4[0] >= 240: // 240.0.0.0/4 reserved + broadcast
			return "reserved"
		}
		return ""
	}
	switch {
	case ip.IsLoopback():
		return "loopback"
	case ip.IsPrivate():
		return "private"
	case ip.IsMulticast(), ip.IsInterfaceLocalMulticast():
		return "multicast"
	case ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast():
		return "link-local"
	case ip.IsUnspecified():
		return "unspecified"
	}
	if len(ip) == net.IPv6len {
		allZero := true
		for _, b := range ip[:12] {
			if b != 0 {
				allZero = false
				break
			}
		}
		if allZero {
			return "IPv4-compatible IPv6"
		}
	}
	return ""
}

func (p *safePolicy) validateIP(ip net.IP) error {
	if ip == nil {
		return fmt.Errorf("%w: invalid destination IP", ErrUnsafeURL)
	}
	if isCloudMetadataIP(ip) {
		return fmt.Errorf("%w: destination IP %s is blocked (cloud metadata)", ErrUnsafeURL, ip)
	}
	reason := blockedIPReason(ip)
	if reason == "" {
		return nil
	}
	if p.allowPrivateIPs && reason != "multicast" && reason != "unspecified" && reason != "invalid" && reason != "IPv4-compatible IPv6" {
		return nil
	}
	return fmt.Errorf("%w: destination IP %s is blocked (%s)", ErrUnsafeURL, ip, reason)
}

func (p *safePolicy) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("httpclient: safeurl: invalid dial address %q: %w", addr, err)
	}
	if ip := net.ParseIP(host); ip != nil {
		if err := p.validateIP(ip); err != nil {
			return nil, err
		}
		return p.dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	host = normalizeHost(host)
	if !p.hostAllowed(host) {
		return nil, fmt.Errorf("%w: host %q is not in allowed_hosts", ErrUnsafeURL, host)
	}
	ips, err := lookupIPAddrs(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve %q: %v", ErrUnsafeURL, host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("%w: resolve %q: no addresses", ErrUnsafeURL, host)
	}
	allowed := make([]net.IP, 0, len(ips))
	var blockedErr error
	for _, entry := range ips {
		if err := p.validateIP(entry.IP); err != nil {
			if blockedErr == nil {
				blockedErr = err
			}
			continue
		}
		allowed = append(allowed, entry.IP)
	}
	if len(allowed) == 0 {
		if blockedErr != nil {
			return nil, blockedErr
		}
		return nil, fmt.Errorf("%w: resolve %q: no allowed addresses", ErrUnsafeURL, host)
	}
	var lastErr error
	for _, ip := range allowed {
		conn, derr := p.dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if derr == nil {
			return conn, nil
		}
		lastErr = derr
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("httpclient: safeurl: dial %s: no address connected", addr)
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	if normalizeHost(a.Hostname()) != normalizeHost(b.Hostname()) {
		return false
	}
	return originPort(a) == originPort(b)
}

func originPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

var sensitiveRequestHeaders = []string{
	"Authorization",
	"Proxy-Authorization",
	"Cookie",
	"Cookie2",
	"X-Api-Key",
	"X-Auth-Token",
	"X-Access-Token",
	"X-Csrf-Token",
}

func stripSensitiveHeaders(h http.Header) {
	if h == nil {
		return
	}
	for _, key := range sensitiveRequestHeaders {
		h.Del(key)
	}
}

func (p *safePolicy) checkRedirect(req *http.Request, via []*http.Request) error {
	if req == nil || req.URL == nil {
		return fmt.Errorf("%w: invalid redirect request", ErrUnsafeURL)
	}
	if len(via) > p.maxRedirects {
		return fmt.Errorf("%w: stopped after %d redirects", ErrUnsafeURL, p.maxRedirects)
	}
	if len(via) > 0 {
		prev := via[len(via)-1]
		if prev != nil && prev.URL != nil {
			if strings.EqualFold(prev.URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
				return fmt.Errorf("%w: redirect from https to http is not allowed", ErrUnsafeURL)
			}
			if !sameOrigin(prev.URL, req.URL) {
				stripSensitiveHeaders(req.Header)
			}
		}
	}
	if err := p.validateURL(req.URL); err != nil {
		return fmt.Errorf("httpclient: safeurl: redirect target blocked: %w", err)
	}
	return nil
}

type safeRoundTripper struct {
	base   http.RoundTripper
	policy *safePolicy
}

func (t *safeRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, fmt.Errorf("%w: nil request URL", ErrUnsafeURL)
	}
	if err := t.policy.validateURL(req.URL); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(req)
}

func (t *safeRoundTripper) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}
