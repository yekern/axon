package cloudupload

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"mime"
	"strings"
)

type ChecksumSpec struct {
	kind     string
	expected []byte
	newHash  func() hash.Hash
}

type Plan struct {
	Key         string
	Reader      io.Reader
	Size        int64
	ContentType string
	ACL         string
	Encryption  string
	Checksum    string
	Multipart   bool
	Caps        Capabilities
}

// Prepare applies the unified cloud upload contract: key/reader/size
// validation, Content-Type and ACL/encryption capability checks, checksum
// parsing, the 16 MiB multipart threshold and streaming verification.
func Prepare(ctx context.Context, key string, r io.Reader, size int64, opts []Option, defaultACL string, caps Capabilities) (*Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if key == "" {
		return nil, fmt.Errorf("%w: object key is required", ErrInvalidUpload)
	}
	if r == nil {
		return nil, fmt.Errorf("%w: reader is required", ErrInvalidUpload)
	}
	if size < -1 {
		return nil, fmt.Errorf("%w: size %d is invalid (want >= 0, or -1 for streaming)", ErrInvalidUpload, size)
	}
	if size < 0 && !caps.Streaming {
		return nil, fmt.Errorf("%w: %s requires a known content length (size >= 0)", ErrUnsupported, caps.Driver)
	}
	o := ResolveOptions(opts)
	if o.ACL == "" {
		o.ACL = defaultACL
	}
	o.ACL = strings.TrimSpace(o.ACL)
	if o.ACL != "" {
		if !caps.ACL {
			return nil, fmt.Errorf("%w: %s per-object ACL is not supported; use a bucket policy or another driver", ErrUnsupported, caps.Driver)
		}
		if hasControlChars(o.ACL) {
			return nil, fmt.Errorf("%w: ACL contains control characters", ErrInvalidUpload)
		}
	}
	ct := strings.TrimSpace(o.ContentType)
	if ct != "" {
		if hasControlChars(ct) {
			return nil, fmt.Errorf("%w: content type contains control characters", ErrInvalidUpload)
		}
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || !strings.Contains(mediaType, "/") || strings.HasPrefix(mediaType, "/") || strings.HasSuffix(mediaType, "/") {
			return nil, fmt.Errorf("%w: invalid content type %q", ErrInvalidUpload, ct)
		}
	}
	enc := strings.ToUpper(strings.TrimSpace(o.Encryption))
	if enc != "" {
		if enc != "AES256" {
			return nil, fmt.Errorf("%w: encryption mode %q is not supported (supported: AES256)", ErrUnsupported, o.Encryption)
		}
		if !caps.Encryption {
			if caps.Driver == "obs" {
				return nil, fmt.Errorf("%w: obs does not support per-object SSE AES256 via this API; configure bucket default encryption (SSE-KMS/SSE-C) in OBS or migrate to s3/oss/cos", ErrUnsupported)
			}
			return nil, fmt.Errorf("%w: %s does not support server-side encryption", ErrUnsupported, caps.Driver)
		}
	}
	checksum, err := ParseChecksum(o.Checksum)
	if err != nil {
		return nil, err
	}
	if checksum != nil && !caps.Checksum {
		return nil, fmt.Errorf("%w: %s does not support upload checksum validation", ErrUnsupported, caps.Driver)
	}
	multipart := size < 0 || size > CloudMultipartThreshold
	if multipart && !caps.Multipart {
		if size < 0 {
			return nil, fmt.Errorf("%w: %s does not support streaming uploads with unknown size", ErrUnsupported, caps.Driver)
		}
		return nil, fmt.Errorf("%w: %s does not support multipart uploads above %d bytes (got %d)", ErrUnsupported, caps.Driver, CloudMultipartThreshold, size)
	}
	return &Plan{
		Key:         key,
		Reader:      NewUploadReader(ctx, r, size, checksum),
		Size:        size,
		ContentType: ct,
		ACL:         o.ACL,
		Encryption:  enc,
		Checksum:    o.Checksum,
		Multipart:   multipart,
		Caps:        caps,
	}, nil
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 && r != '\t' || r == 0x7f {
			return true
		}
	}
	return false
}

// ParseChecksum parses "md5:<hex|base64>" or "sha256:<hex|base64>".
func ParseChecksum(spec string) (*ChecksumSpec, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}
	algo, val, ok := strings.Cut(spec, ":")
	if !ok {
		return nil, fmt.Errorf("%w: checksum must be md5:<hex|base64> or sha256:<hex|base64>", ErrInvalidUpload)
	}
	algo = strings.ToLower(strings.TrimSpace(algo))
	val = strings.TrimSpace(val)
	var size int
	var newHash func() hash.Hash
	switch algo {
	case "md5":
		size, newHash = 16, md5.New
	case "sha256":
		size, newHash = 32, sha256.New
	default:
		return nil, fmt.Errorf("%w: checksum algorithm %q is not supported (supported: md5, sha256)", ErrUnsupported, algo)
	}
	var expected []byte
	if b, err := hex.DecodeString(val); err == nil && len(b) == size {
		expected = b
	} else if b, err := base64.StdEncoding.DecodeString(val); err == nil && len(b) == size {
		expected = b
	} else if b, err := base64.RawStdEncoding.DecodeString(val); err == nil && len(b) == size {
		expected = b
	}
	if expected == nil {
		return nil, fmt.Errorf("%w: invalid %s checksum %q", ErrInvalidUpload, algo, val)
	}
	return &ChecksumSpec{kind: algo, expected: expected, newHash: newHash}, nil
}
