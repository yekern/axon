// Package drivers contains the optional built-in cloud storage driver
// implementations (S3, OSS, COS, OBS, Kodo). The package never imports the
// public filesystem facade; it depends on the leaf filesystem/driver contract,
// internal/cloudupload and internal/cloudutil instead. Each driver file is
// isolated by fine-grained build tags and can be compiled independently.
package drivers

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/filesystem/driver"
	"github.com/yekern/axon/filesystem/internal/cloudupload"
	"github.com/yekern/axon/filesystem/internal/cloudutil"
)

type (
	Storage        = driver.Storage
	FileInfo       = driver.FileInfo
	PutOption      = driver.PutOption
	Capabilities   = driver.Capabilities
	multipartPart  = cloudupload.Part
	multipartHooks = cloudupload.Hooks
)

var (
	ErrUnsupported      = driver.ErrUnsupported
	ErrNotFound         = driver.ErrNotFound
	ErrChecksumMismatch = driver.ErrChecksumMismatch
	ErrSizeMismatch     = driver.ErrSizeMismatch
	ErrInvalidUpload    = driver.ErrInvalidUpload
)

const (
	CloudMultipartThreshold = driver.CloudMultipartThreshold
	CloudMultipartPartSize  = driver.CloudMultipartPartSize
	cloudPartMaxAttempts    = cloudupload.PartMaxAttempts
)

func DriverCapabilities(name string) (Capabilities, bool) {
	return cloudupload.DriverCapabilities(name)
}

func prepareCloudPut(ctx context.Context, key string, r io.Reader, size int64, opts []PutOption, defaultACL string, caps Capabilities) (*cloudupload.Plan, error) {
	return cloudupload.Prepare(ctx, key, r, size, opts, defaultACL, caps)
}

func runMultipartUpload(ctx context.Context, r io.Reader, size, partSize int64, hooks multipartHooks) error {
	return cloudupload.RunMultipartUpload(ctx, r, size, partSize, hooks)
}

func uploadReaderError(r io.Reader) error { return cloudupload.ReaderError(r) }

func normalizeDomain(domain string) string { return cloudutil.NormalizeDomain(domain) }

func newCloudTransport() *http.Transport { return cloudutil.NewCloudTransport() }

func newCloudHTTPClient() *http.Client { return cloudutil.NewCloudHTTPClient() }

func parseIntHeader(v string) int64 { return cloudutil.ParseIntHeader(v) }

func parseLastModified(v string) time.Time { return cloudutil.ParseLastModified(v) }

func headerVal(h map[string][]string, key string) string { return cloudutil.HeaderVal(h, key) }

func escapeKey(key string) string { return cloudutil.EscapeKey(key) }

func validateTTL(ttl time.Duration) error { return cloudutil.ValidateTTL(ttl) }

func diskCredentials(d config.StorageDisk) (ak, sk string) {
	return cloudutil.DiskCredentials(d)
}

func checkNoCredentials(d config.StorageDisk) error {
	missing, err := cloudutil.CheckCredentials(d)
	if err != nil {
		return err
	}
	if missing {
		return driver.ErrNoCredentials
	}
	return nil
}
