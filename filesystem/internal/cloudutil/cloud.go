// Package cloudutil holds shared cloud-driver infrastructure: credentials,
// HTTP transport, URL/header parsing and presign TTL validation. It must not
// import the public filesystem facade.
package cloudutil

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yekern/axon/config"
)

// NormalizeDomain strips any scheme and trailing slash.
func NormalizeDomain(domain string) string {
	domain = strings.TrimSpace(domain)
	domain = strings.TrimSuffix(domain, "/")
	domain = strings.TrimPrefix(domain, "https://")
	domain = strings.TrimPrefix(domain, "http://")
	return domain
}

// NewCloudTransport returns a bounded shared transport shape (no overall
// Client.Timeout, so streaming uploads/downloads are not cut off mid-body).
func NewCloudTransport() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
}

// NewCloudHTTPClient returns an HTTP client using NewCloudTransport.
func NewCloudHTTPClient() *http.Client {
	return &http.Client{Transport: NewCloudTransport()}
}

// IsCloudDriver reports whether a cloud driver requires static credentials in
// production.
func IsCloudDriver(driver string) bool {
	switch driver {
	case "s3", "oss", "cos", "obs", "kodo":
		return true
	}
	return false
}

// DiskCredentials normalizes access credentials (COS falls back to secret_id).
func DiskCredentials(d config.StorageDisk) (ak, sk string) {
	ak = d.AccessKey
	if d.Driver == "cos" && ak == "" {
		ak = d.SecretID
	}
	return ak, d.SecretKey
}

// CheckCredentials reports (missing=true,nil) when both credentials are empty,
// an error when exactly one is provided, and (false,nil) when complete.
func CheckCredentials(d config.StorageDisk) (missing bool, err error) {
	ak, sk := DiskCredentials(d)
	switch {
	case ak == "" && sk == "":
		return true, nil
	case ak == "" || sk == "":
		return false, fmt.Errorf("filesystem: %s requires both access_key and secret_key", d.Driver)
	default:
		return false, nil
	}
}

// ParseIntHeader parses a Content-Length-style header value.
func ParseIntHeader(v string) int64 {
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

// ParseLastModified parses an RFC1123 Last-Modified header.
func ParseLastModified(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC1123, v)
	return t
}

// HeaderVal returns the first value of a header map, case-insensitive.
func HeaderVal(h map[string][]string, key string) string {
	if v := h[key]; len(v) > 0 {
		return v[0]
	}
	for k, v := range h {
		if strings.EqualFold(k, key) && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

// EscapeKey path-escapes each segment while preserving "/" separators.
func EscapeKey(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// MaxSignedTTL bounds presigned URL lifetimes to at most 7 days.
const MaxSignedTTL = 7 * 24 * time.Hour

// ValidateTTL rejects non-positive or overly long presign TTLs.
func ValidateTTL(ttl time.Duration) error {
	if ttl < time.Second || ttl > MaxSignedTTL {
		return fmt.Errorf("filesystem: presign ttl must be within [1s, 7 days], got %s", ttl)
	}
	return nil
}
