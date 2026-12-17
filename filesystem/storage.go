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
	// operation (UploadURL, SignedURL on local, …). Callers degrade to a
	// server-side proxy upload.
	ErrUnsupported = errors.New("storage: operation not supported by this driver")
	// ErrNotFound is returned when the object does not exist.
	ErrNotFound = errors.New("storage: object not found")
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

// FileInfo describes a stored object.
type FileInfo struct {
	Key          string
	ETag         string
	ContentType  string
	Size         int64
	LastModified time.Time
}

// PutOption mutates the put request. Unknown options are ignored per driver.
type PutOption func(*PutOptions)

// PutOptions is the resolved set of put options.
type PutOptions struct {
	ContentType string
	ACL         string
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

func resolvePutOptions(opts []PutOption) PutOptions {
	var o PutOptions
	for _, apply := range opts {
		apply(&o)
	}
	return o
}
