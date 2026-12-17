package filesystem

import (
	"net/http"
	"time"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/filesystem/internal/cloudutil"
)

func normalizeDomain(domain string) string { return cloudutil.NormalizeDomain(domain) }

func newCloudTransport() *http.Transport { return cloudutil.NewCloudTransport() }

func newCloudHTTPClient() *http.Client { return cloudutil.NewCloudHTTPClient() }

func isCloudDriver(driver string) bool { return cloudutil.IsCloudDriver(driver) }

func diskCredentials(d config.StorageDisk) (ak, sk string) {
	return cloudutil.DiskCredentials(d)
}

// mockIfNoAK is retained as a package adapter; built-in cloud drivers now live
// in filesystem/drivers and return driver.ErrNoCredentials, which newDisk maps
// to this process-local memory fallback.
func mockIfNoAK(d config.StorageDisk) (Storage, bool, error) {
	missing, err := cloudutil.CheckCredentials(d)
	if err != nil {
		return nil, false, err
	}
	if missing {
		return newMemory(d.Domain), true, nil
	}
	return nil, false, nil
}

func parseIntHeader(v string) int64 { return cloudutil.ParseIntHeader(v) }

func parseLastModified(v string) time.Time { return cloudutil.ParseLastModified(v) }

func headerVal(h map[string][]string, key string) string {
	return cloudutil.HeaderVal(h, key)
}

func escapeKey(key string) string { return cloudutil.EscapeKey(key) }

const maxSignedTTL = cloudutil.MaxSignedTTL

func validateTTL(ttl time.Duration) error { return cloudutil.ValidateTTL(ttl) }
