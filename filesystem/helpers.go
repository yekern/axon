package filesystem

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

// normalizeDomain strips any scheme and trailing slash so URL/Get/SignedURL
// prepend https:// exactly once (Kodo's MakePrivateURL wants a bare domain).
func normalizeDomain(domain string) string {
	domain = strings.TrimSpace(domain)
	domain = strings.TrimSuffix(domain, "/")
	domain = strings.TrimPrefix(domain, "https://")
	domain = strings.TrimPrefix(domain, "http://")
	return domain
}

// newCloudTransport returns a shared transport shape with bounded dial/TLS/
// response-header timeouts. No overall Client.Timeout is used so streaming
// uploads/downloads are not cut off mid-body.
func newCloudTransport() *http.Transport {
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

func newCloudHTTPClient() *http.Client {
	return &http.Client{Transport: newCloudTransport()}
}

// isCloudDriver reports whether a cloud driver must carry static credentials
// in production. local never requires them; cloud drivers (including s3, which
// signs with the configured static key pair) are rejected when credentials are
// missing.
func isCloudDriver(driver string) bool {
	switch driver {
	case "s3", "oss", "cos", "obs", "kodo":
		return true
	}
	return false
}

// diskCredentials normalizes a disk's access credentials. COS documents
// secret_id/secret_key; everything else uses access_key/secret_key. COS falls
// back to access_key when secret_id is empty.
func diskCredentials(d config.StorageDisk) (ak, sk string) {
	ak = d.AccessKey
	if d.Driver == "cos" && ak == "" {
		ak = d.SecretID
	}
	return ak, d.SecretKey
}

// mockIfNoAK returns a process-local memory fallback for a cloud disk with no
// credentials at all (tasks.md T11 "无 AK 时 mock"), so local development and
// unit tests run without a live cloud account. A partially configured disk
// (exactly one credential) is a configuration error, not a mock. Production is
// guarded separately in bootstrap.assemble.
func mockIfNoAK(d config.StorageDisk) (Storage, bool, error) {
	ak, sk := diskCredentials(d)
	switch {
	case ak == "" && sk == "":
		return newMemory(d.Domain), true, nil
	case ak == "" || sk == "":
		return nil, false, fmt.Errorf("filesystem: %s requires both access_key and secret_key", d.Driver)
	default:
		return nil, false, nil
	}
}

// parseIntHeader parses a Content-Length-style header value, returning 0 on
// absence or error.
func parseIntHeader(v string) int64 {
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

// parseLastModified parses an RFC1123 Last-Modified header, returning the zero
// time on absence or error.
func parseLastModified(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC1123, v)
	return t
}

// headerVal returns the first value of a map[string][]string header map (OBS
// BaseModel.ResponseHeaders). The lookup is case-insensitive because OBS
// lowercases its header keys.
func headerVal(h map[string][]string, key string) string {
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

// escapeKey path-escapes each segment of a key while preserving "/" separators,
// so a key containing "?", "#", "%", or spaces cannot inject a query string or
// fragment into a generated public URL.
func escapeKey(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// maxSignedTTL bounds presigned URL lifetimes to at most 7 days.
const maxSignedTTL = 7 * 24 * time.Hour

// validateTTL rejects non-positive or overly long presign TTLs before any SDK
// signer converts them (avoiding truncation/overflow and unlimited lifetimes).
func validateTTL(ttl time.Duration) error {
	if ttl < time.Second || ttl > maxSignedTTL {
		return fmt.Errorf("filesystem: presign ttl must be within [1s, 7 days], got %s", ttl)
	}
	return nil
}
