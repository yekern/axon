// Package cloudupload owns the unified cloud upload contract: option/capability
// validation, streaming size/checksum readers and bounded multipart execution.
// It must not import the public filesystem facade.
package cloudupload

import (
	"errors"
)

var (
	// ErrUnsupported is returned when a driver cannot perform an optional
	// operation or rejects an unsupported Put option.
	ErrUnsupported = errors.New("storage: operation not supported by this driver")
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
	// switch from a single PUT to multipart upload.
	CloudMultipartThreshold int64 = 16 << 20 // 16 MiB
	// CloudMultipartPartSize is the default part size for manual multipart
	// uploads.
	CloudMultipartPartSize int64 = 8 << 20 // 8 MiB
)

// Options is the resolved set of put options.
type Options struct {
	ContentType string
	ACL         string
	// Checksum optionally validates the uploaded bytes before commit, in the
	// form "md5:<hex|base64>" or "sha256:<hex|base64>".
	Checksum string
	// Encryption requests server-side encryption. "AES256" is the supported
	// SSE mode for S3/OSS/COS; other drivers/modes fail with ErrUnsupported.
	Encryption string
}

// Option mutates a put request.
type Option func(*Options)

// WithContentType sets the object's Content-Type.
func WithContentType(ct string) Option {
	return func(o *Options) { o.ContentType = ct }
}

// WithACL sets the object's access-control (driver-specific).
func WithACL(acl string) Option {
	return func(o *Options) { o.ACL = acl }
}

// WithChecksum validates uploaded bytes against want.
func WithChecksum(want string) Option {
	return func(o *Options) { o.Checksum = want }
}

// WithEncryption requests server-side encryption (AES256).
func WithEncryption(mode string) Option {
	return func(o *Options) { o.Encryption = mode }
}

// ResolveOptions applies options in order.
func ResolveOptions(opts []Option) Options {
	var o Options
	for _, apply := range opts {
		if apply != nil {
			apply(&o)
		}
	}
	return o
}

// Capabilities is the explicit ACL/encryption/multipart/streaming support
// matrix for a cloud driver.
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
		return Capabilities{Driver: "kodo", ACL: false, Encryption: false, Multipart: true, Streaming: true, Checksum: true}, true
	default:
		return Capabilities{}, false
	}
}
