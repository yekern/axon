// Package driver is the leaf contract for storage drivers. It contains shared
// interfaces/types/options/errors and aliases the upload engine contract from
// internal/cloudupload without importing the public filesystem facade.
package driver

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/filesystem/internal/cloudupload"
)

// Sentinel errors shared across drivers.
var (
	ErrUnsupported      = cloudupload.ErrUnsupported
	ErrNotFound         = errors.New("storage: object not found")
	ErrChecksumMismatch = cloudupload.ErrChecksumMismatch
	ErrSizeMismatch     = cloudupload.ErrSizeMismatch
	ErrInvalidUpload    = cloudupload.ErrInvalidUpload
	// ErrNoCredentials signals a cloud driver Open with both credentials empty;
	// the public filesystem manager translates it to the process-local memory
	// mock. Drivers never construct memory themselves.
	ErrNoCredentials = errors.New("filesystem: no cloud credentials")
)

const (
	CloudMultipartThreshold int64 = cloudupload.CloudMultipartThreshold
	CloudMultipartPartSize  int64 = cloudupload.CloudMultipartPartSize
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
	URL(ctx context.Context, key string) string
	SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error)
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

// Driver constructs a disk from its config.
type Driver interface {
	Name() string
	Open(cfg config.StorageDisk, baseURL string) (Storage, error)
}

type PutOption = cloudupload.Option
type PutOptions = cloudupload.Options
type Capabilities = cloudupload.Capabilities

func WithContentType(ct string) PutOption { return cloudupload.WithContentType(ct) }
func WithACL(acl string) PutOption        { return cloudupload.WithACL(acl) }
func WithChecksum(want string) PutOption  { return cloudupload.WithChecksum(want) }
func WithEncryption(mode string) PutOption {
	return cloudupload.WithEncryption(mode)
}

func ResolvePutOptions(opts []PutOption) PutOptions {
	return cloudupload.ResolveOptions(opts)
}

func DriverCapabilities(name string) (Capabilities, bool) {
	return cloudupload.DriverCapabilities(name)
}
