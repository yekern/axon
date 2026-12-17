// Package filesystem provides a unified object-storage interface with pluggable
// backends (local filesystem, S3, OSS, COS, OBS, Kodo), organized into named
// "disks" (storage.md §2).
package filesystem

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/yekern/axon/filesystem/internal/cloudupload"
)

// Sentinel errors shared across drivers.
var (
	// ErrUnsupported is returned when a driver cannot perform an optional
	// operation (UploadURL, SignedURL on local, …) or rejects an unsupported
	// Put option (ACL/encryption/multipart). Callers degrade explicitly.
	ErrUnsupported = cloudupload.ErrUnsupported
	// ErrNotFound is returned when the object does not exist.
	ErrNotFound = errors.New("storage: object not found")
	// ErrChecksumMismatch is returned when a streaming upload does not match
	// the checksum supplied via WithChecksum.
	ErrChecksumMismatch = cloudupload.ErrChecksumMismatch
	// ErrSizeMismatch is returned when the streamed bytes do not match the
	// declared Content-Length size.
	ErrSizeMismatch = cloudupload.ErrSizeMismatch
	// ErrInvalidUpload is returned for invalid upload arguments/options such as
	// a nil reader, negative size, or malformed Content-Type/checksum.
	ErrInvalidUpload = cloudupload.ErrInvalidUpload
)

const (
	// CloudMultipartThreshold is the unified boundary above which cloud drivers
	// switch from a single PUT to multipart upload. Unknown size (-1) always
	// takes the streaming/multipart path when supported.
	CloudMultipartThreshold int64 = cloudupload.CloudMultipartThreshold
	// CloudMultipartPartSize is the default part size for manual multipart
	// uploads (must be >= provider minimum; 8 MiB satisfies common 100 KiB /
	// 5 MiB minimums).
	CloudMultipartPartSize int64 = cloudupload.CloudMultipartPartSize
)

// Storage is the common object-store contract every disk implements.
type Storage interface {
	Put(ctx context.Context, key string, r io.Reader, size int64, opts ...PutOption) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
	Exists(ctx context.Context, key string) (bool, error)
	Stat(ctx context.Context, key string) (FileInfo, error)
	List(ctx context.Context, prefix string, limit int) ([]FileInfo, error)
	Copy(ctx context.Context, src, dst string) error
	Move(ctx context.Context, src, dst string) error
	// URL returns a public (unsigned) URL for key, or "" when the driver has
	// no public endpoint.
	URL(ctx context.Context, key string) string
	// SignedURL returns a temporary signed download URL.
	SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error)
	// UploadURL returns a temporary signed direct-upload URL (optional).
	UploadURL(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// FileInfo describes a stored object. ETag is the provider-returned entity
// tag with surrounding quotes stripped; for single-part uploads it is often
// the content MD5, while multipart/composite ETags are opaque and must not
// be treated as a cryptographic checksum. Use WithChecksum for client-side
// validation.
type FileInfo struct {
	Key          string
	ETag         string
	ContentType  string
	Size         int64
	LastModified time.Time
}

// PutOption mutates the put request. Cloud drivers validate options centrally
// in cloudupload; local/memory keep their existing behavior where unsupported
// options are rejected/ignored as documented.
type PutOption = cloudupload.Option

// PutOptions is the resolved set of put options.
type PutOptions = cloudupload.Options

// WithContentType sets the object's Content-Type.
func WithContentType(ct string) PutOption { return cloudupload.WithContentType(ct) }

// WithACL sets the object's access-control (driver-specific; OSS/COS/OBS
// support it, the s3 driver rejects non-empty ACLs with an error — use a
// bucket policy instead).
func WithACL(acl string) PutOption { return cloudupload.WithACL(acl) }

// WithChecksum validates uploaded bytes against want, formatted as
// "md5:<hex|base64>" or "sha256:<hex|base64>".
func WithChecksum(want string) PutOption { return cloudupload.WithChecksum(want) }

// WithEncryption requests server-side encryption (currently "AES256" on
// S3/OSS/COS; unsupported drivers/modes return ErrUnsupported).
func WithEncryption(mode string) PutOption { return cloudupload.WithEncryption(mode) }

// Capabilities is the explicit ACL/encryption/multipart/streaming support
// matrix for a cloud driver (local/memory are outside this matrix).
type Capabilities = cloudupload.Capabilities

// DriverCapabilities returns the documented capability matrix for a cloud
// driver. Unknown drivers return (zero, false).
func DriverCapabilities(driver string) (Capabilities, bool) {
	return cloudupload.DriverCapabilities(driver)
}

func resolvePutOptions(opts []PutOption) PutOptions {
	return cloudupload.ResolveOptions(opts)
}
