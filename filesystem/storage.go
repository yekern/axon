// Package filesystem provides a unified object-storage interface with pluggable
// backends (local filesystem, S3, OSS, COS, OBS, Kodo), organized into named
// "disks" (storage.md §2).
package filesystem

import (
	"context"
	"errors"
	"io"
	"time"
)

// Sentinel errors shared across drivers.
var (
	// ErrUnsupported is returned when a driver cannot perform an optional
	// operation (UploadURL, SignedURL on local, …) or rejects an unsupported
	// Put option (ACL/encryption/multipart). Callers degrade explicitly.
	ErrUnsupported = errors.New("storage: operation not supported by this driver")
	// ErrNotFound is returned when the object does not exist.
	ErrNotFound = errors.New("storage: object not found")
	// ErrChecksumMismatch is returned when a streaming upload does not match
	// the checksum supplied via WithChecksum.
	ErrChecksumMismatch = errors.New("storage: upload checksum mismatch")
	// ErrSizeMismatch is returned when the streamed bytes do not match the
	// declared Content-Length size.
	ErrSizeMismatch = errors.New("storage: upload size mismatch")
	// ErrInvalidUpload is returned for invalid upload arguments/options such as
	// a nil reader, negative size, or malformed Content-Type/checksum.
	ErrInvalidUpload = errors.New("storage: invalid upload request")
)

const (
	// CloudMultipartThreshold is the unified boundary above which cloud drivers
	// switch from a single PUT to multipart upload. Unknown size (-1) always
	// takes the streaming/multipart path when supported.
	CloudMultipartThreshold int64 = 16 << 20 // 16 MiB
	// CloudMultipartPartSize is the default part size for manual multipart
	// uploads (must be >= provider minimum; 8 MiB satisfies common 100 KiB /
	// 5 MiB minimums).
	CloudMultipartPartSize int64 = 8 << 20 // 8 MiB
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
// (T85); local/memory keep their existing behavior where unsupported options
// are rejected/ignored as documented.
type PutOption func(*PutOptions)

// PutOptions is the resolved set of put options.
type PutOptions struct {
	ContentType string
	ACL         string
	// Checksum optionally validates the uploaded bytes before commit, in the
	// form "md5:<hex|base64>" or "sha256:<hex|base64>". It is verified while
	// streaming (no full buffering); mismatches fail with ErrChecksumMismatch.
	Checksum string
	// Encryption requests server-side encryption. "AES256" is the supported
	// SSE mode for S3/OSS/COS; other drivers/modes fail with ErrUnsupported.
	Encryption string
}

// WithContentType sets the object's Content-Type.
func WithContentType(ct string) PutOption {
	return func(o *PutOptions) { o.ContentType = ct }
}

// WithACL sets the object's access-control (driver-specific; OSS/COS/OBS
// support it, the s3 driver rejects non-empty ACLs with an error — use a
// bucket policy instead).
func WithACL(acl string) PutOption {
	return func(o *PutOptions) { o.ACL = acl }
}

// WithChecksum validates uploaded bytes against want, formatted as
// "md5:<hex|base64>" or "sha256:<hex|base64>".
func WithChecksum(want string) PutOption {
	return func(o *PutOptions) { o.Checksum = want }
}

// WithEncryption requests server-side encryption (currently "AES256" on
// S3/OSS/COS; unsupported drivers/modes return ErrUnsupported).
func WithEncryption(mode string) PutOption {
	return func(o *PutOptions) { o.Encryption = mode }
}

// Capabilities is the explicit ACL/encryption/multipart/streaming support
// matrix for a cloud driver (local/memory are outside this matrix).
type Capabilities struct {
	Driver     string
	ACL        bool
	Encryption bool // AES256 server-side encryption
	Multipart  bool
	Streaming  bool // size == -1 unknown-length streaming
	Checksum   bool // client-side streaming checksum validation
}

// DriverCapabilities returns the documented capability matrix for a cloud
// driver. Unknown drivers return (zero, false).
func DriverCapabilities(driver string) (Capabilities, bool) {
	switch driver {
	case "s3":
		return Capabilities{Driver: "s3", ACL: false, Encryption: true, Multipart: true, Streaming: true, Checksum: true}, true
	case "oss":
		return Capabilities{Driver: "oss", ACL: true, Encryption: true, Multipart: true, Streaming: true, Checksum: true}, true
	case "cos":
		return Capabilities{Driver: "cos", ACL: true, Encryption: true, Multipart: true, Streaming: true, Checksum: true}, true
	case "obs":
		return Capabilities{Driver: "obs", ACL: true, Encryption: false, Multipart: true, Streaming: true, Checksum: true}, true
	case "kodo":
		return Capabilities{Driver: "kodo", ACL: false, Encryption: false, Multipart: false, Streaming: false, Checksum: true}, true
	default:
		return Capabilities{}, false
	}
}

func resolvePutOptions(opts []PutOption) PutOptions {
	var o PutOptions
	for _, apply := range opts {
		if apply != nil {
			apply(&o)
		}
	}
	return o
}
