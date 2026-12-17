// Package filesystem provides a unified object-storage interface with pluggable
// backends (local filesystem, S3, OSS, COS, OBS, Kodo), organized into named
// "disks" (storage.md §2).
package filesystem

import "github.com/yekern/axon/filesystem/driver"

// Sentinel errors shared across drivers.
var (
	// ErrUnsupported is returned when a driver cannot perform an optional
	// operation (UploadURL, SignedURL on local, …) or rejects an unsupported
	// Put option (ACL/encryption/multipart). Callers degrade explicitly.
	ErrUnsupported = driver.ErrUnsupported
	// ErrNotFound is returned when the object does not exist.
	ErrNotFound = driver.ErrNotFound
	// ErrChecksumMismatch is returned when a streaming upload does not match
	// the checksum supplied via WithChecksum.
	ErrChecksumMismatch = driver.ErrChecksumMismatch
	// ErrSizeMismatch is returned when the streamed bytes do not match the
	// declared Content-Length size.
	ErrSizeMismatch = driver.ErrSizeMismatch
	// ErrInvalidUpload is returned for invalid upload arguments/options such as
	// a nil reader, negative size, or malformed Content-Type/checksum.
	ErrInvalidUpload = driver.ErrInvalidUpload
)

const (
	// CloudMultipartThreshold is the unified boundary above which cloud drivers
	// switch from a single PUT to multipart upload.
	CloudMultipartThreshold int64 = driver.CloudMultipartThreshold
	// CloudMultipartPartSize is the default part size for manual multipart
	// uploads.
	CloudMultipartPartSize int64 = driver.CloudMultipartPartSize
)

// Storage is the common object-store contract every disk implements.
type Storage = driver.Storage

// FileInfo describes a stored object. ETag is the provider-returned entity tag
// with surrounding quotes stripped; use WithChecksum for client-side validation.
type FileInfo = driver.FileInfo

// PutOption mutates the put request.
type PutOption = driver.PutOption

// PutOptions is the resolved set of put options.
type PutOptions = driver.PutOptions

// WithContentType sets the object's Content-Type.
func WithContentType(ct string) PutOption { return driver.WithContentType(ct) }

// WithACL sets the object's access-control (driver-specific).
func WithACL(acl string) PutOption { return driver.WithACL(acl) }

// WithChecksum validates uploaded bytes against want, formatted as
// "md5:<hex|base64>" or "sha256:<hex|base64>".
func WithChecksum(want string) PutOption { return driver.WithChecksum(want) }

// WithEncryption requests server-side encryption (currently "AES256" on
// S3/OSS/COS; unsupported drivers/modes return ErrUnsupported).
func WithEncryption(mode string) PutOption { return driver.WithEncryption(mode) }

// Capabilities is the explicit ACL/encryption/multipart/streaming support
// matrix for a cloud driver (local/memory are outside this matrix).
type Capabilities = driver.Capabilities

// DriverCapabilities returns the documented capability matrix for a cloud
// driver. Unknown drivers return (zero, false).
func DriverCapabilities(name string) (Capabilities, bool) {
	return driver.DriverCapabilities(name)
}

func resolvePutOptions(opts []PutOption) PutOptions {
	return driver.ResolvePutOptions(opts)
}
