package filesystem

import (
	"strconv"
	"time"

	"github.com/yekern/axon/config"
)

// mockIfNoAK returns a memory fallback when a cloud disk has no credentials,
// so local development and unit tests run without a live cloud account
// (tasks.md T11 "无 AK 时 mock"). The second result is false when credentials
// are present and a real driver must be constructed.
func mockIfNoAK(d config.StorageDisk) (Storage, bool) {
	if d.AccessKey == "" || d.SecretKey == "" {
		return newMemory(d.Domain), true
	}
	return nil, false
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
// BaseModel.ResponseHeaders).
func headerVal(h map[string][]string, key string) string {
	if v := h[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}
