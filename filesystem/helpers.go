package filesystem

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yekern/axon/config"
)

// normalizeDomain strips any scheme and trailing slash so URL/Get/SignedURL
// prepend https:// exactly once (Kodo's MakePrivateURL wants a bare domain).
func normalizeDomain(domain string) string {
	domain = strings.TrimSpace(domain)
	domain = strings.TrimSuffix(domain, "/")
	domain = strings.TrimPrefix(domain, "https://")
	domain = strings.TrimPrefix(domain, "http://")
	return domain
}

// newCloudTransport returns a shared transport shape with bounded dial/TLS/
// response-header timeouts. No overall Client.Timeout is used so streaming
// uploads/downloads are not cut off mid-body.
func newCloudTransport() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
}

func newCloudHTTPClient() *http.Client {
	return &http.Client{Transport: newCloudTransport()}
}

// isCloudDriver reports whether a cloud driver must carry static credentials
// in production. local never requires them; cloud drivers (including s3, which
// signs with the configured static key pair) are rejected when credentials are
// missing.
func isCloudDriver(driver string) bool {
	switch driver {
	case "s3", "oss", "cos", "obs", "kodo":
		return true
	}
	return false
}

// diskCredentials normalizes a disk's access credentials. COS documents
// secret_id/secret_key; everything else uses access_key/secret_key. COS falls
// back to access_key when secret_id is empty.
func diskCredentials(d config.StorageDisk) (ak, sk string) {
	ak = d.AccessKey
	if d.Driver == "cos" && ak == "" {
		ak = d.SecretID
	}
	return ak, d.SecretKey
}

// mockIfNoAK returns a process-local memory fallback for a cloud disk with no
// credentials at all (tasks.md T11 "无 AK 时 mock"), so local development and
// unit tests run without a live cloud account. A partially configured disk
// (exactly one credential) is a configuration error, not a mock. Production is
// guarded separately in bootstrap.assemble.
func mockIfNoAK(d config.StorageDisk) (Storage, bool, error) {
	ak, sk := diskCredentials(d)
	switch {
	case ak == "" && sk == "":
		return newMemory(d.Domain), true, nil
	case ak == "" || sk == "":
		return nil, false, fmt.Errorf("filesystem: %s requires both access_key and secret_key", d.Driver)
	default:
		return nil, false, nil
	}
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
// BaseModel.ResponseHeaders). The lookup is case-insensitive because OBS
// lowercases its header keys.
func headerVal(h map[string][]string, key string) string {
	if v := h[key]; len(v) > 0 {
		return v[0]
	}
	for k, v := range h {
		if strings.EqualFold(k, key) && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

// escapeKey path-escapes each segment of a key while preserving "/" separators,
// so a key containing "?", "#", "%", or spaces cannot inject a query string or
// fragment into a generated public URL.
func escapeKey(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// maxSignedTTL bounds presigned URL lifetimes to at most 7 days.
const maxSignedTTL = 7 * 24 * time.Hour

// validateTTL rejects non-positive or overly long presign TTLs before any SDK
// signer converts them (avoiding truncation/overflow and unlimited lifetimes).
func validateTTL(ttl time.Duration) error {
	if ttl < time.Second || ttl > maxSignedTTL {
		return fmt.Errorf("filesystem: presign ttl must be within [1s, 7 days], got %s", ttl)
	}
	return nil
}

type uploadChecksumSpec struct {
	kind     string
	expected []byte
	newHash  func() hash.Hash
}

type cloudPutPlan struct {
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

// prepareCloudPut applies the unified cloud upload contract: key/reader/size
// validation, Content-Type and ACL/encryption capability checks, checksum
// parsing, the 16 MiB multipart threshold and streaming size/checksum
// verification. Drivers then only map the plan to SDK calls.
func prepareCloudPut(ctx context.Context, key string, r io.Reader, size int64, opts []PutOption, defaultACL string, caps Capabilities) (*cloudPutPlan, error) {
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
	o := resolvePutOptions(opts)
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
	checksum, err := parseUploadChecksum(o.Checksum)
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
	return &cloudPutPlan{
		Key:         key,
		Reader:      newUploadReader(ctx, r, size, checksum),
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

func parseUploadChecksum(spec string) (*uploadChecksumSpec, error) {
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
	return &uploadChecksumSpec{kind: algo, expected: expected, newHash: newHash}, nil
}

// uploadReader enforces context cancellation, declared Content-Length and an
// optional streaming checksum without buffering the payload.
type uploadReader struct {
	ctx          context.Context
	r            io.Reader
	expectedSize int64
	count        int64
	check        *uploadChecksumSpec
	hash         hash.Hash
	sizeReached  bool
	eof          bool
	err          error
}

func newUploadReader(ctx context.Context, r io.Reader, size int64, check *uploadChecksumSpec) io.Reader {
	u := &uploadReader{ctx: ctx, r: r, expectedSize: size, check: check}
	if check != nil {
		u.hash = check.newHash()
	}
	return u
}

func (u *uploadReader) Read(p []byte) (int, error) {
	if u.err != nil {
		return 0, u.err
	}
	if u.eof {
		return 0, io.EOF
	}
	if err := u.ctx.Err(); err != nil {
		u.err = err
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if u.sizeReached {
		var probe [1]byte
		n, err := u.r.Read(probe[:])
		if n > 0 {
			u.err = fmt.Errorf("%w: upload exceeds declared size %d", ErrSizeMismatch, u.expectedSize)
			return 0, u.err
		}
		if err == io.EOF {
			u.eof = true
			return 0, io.EOF
		}
		if err != nil {
			u.err = err
			return 0, err
		}
		return 0, nil
	}
	n, err := u.r.Read(p)
	if n > 0 {
		u.count += int64(n)
		if u.hash != nil {
			_, _ = u.hash.Write(p[:n])
		}
		if u.expectedSize >= 0 && u.count > u.expectedSize {
			u.err = fmt.Errorf("%w: read %d bytes, declared size %d", ErrSizeMismatch, u.count, u.expectedSize)
			return n, u.err
		}
	}
	if err != nil {
		if errors.Is(err, io.EOF) {
			if verr := u.verify(); verr != nil {
				u.err = verr
				return n, verr
			}
			u.eof = true
			return n, io.EOF
		}
		u.err = err
		return n, err
	}
	if u.expectedSize >= 0 && u.count == u.expectedSize {
		if verr := u.verifyChecksum(); verr != nil {
			u.err = verr
			return n, verr
		}
		u.sizeReached = true
	}
	return n, nil
}

func (u *uploadReader) verifyChecksum() error {
	if u.check == nil {
		return nil
	}
	got := u.hash.Sum(nil)
	if !bytes.Equal(got, u.check.expected) {
		return fmt.Errorf("%w: %s got %x want %x", ErrChecksumMismatch, u.check.kind, got, u.check.expected)
	}
	return nil
}

func (u *uploadReader) verify() error {
	if u.expectedSize >= 0 && u.count != u.expectedSize {
		return fmt.Errorf("%w: read %d bytes, declared size %d", ErrSizeMismatch, u.count, u.expectedSize)
	}
	return u.verifyChecksum()
}

type multipartPart struct {
	Number int
	ETag   string
}

type multipartHooks struct {
	Initiate   func(ctx context.Context) (uploadID string, err error)
	UploadPart func(ctx context.Context, uploadID string, partNumber int, data []byte) (etag string, err error)
	Complete   func(ctx context.Context, uploadID string, parts []multipartPart) error
	Abort      func(ctx context.Context, uploadID string) error
}

const cloudPartMaxAttempts = 3

// runMultipartUpload streams a reader in bounded parts, retries each part a
// bounded number of times, and aborts the remote multipart upload on any
// cancellation/read/checksum/size/complete failure.
func runMultipartUpload(ctx context.Context, r io.Reader, size, partSize int64, hooks multipartHooks) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if hooks.Initiate == nil || hooks.UploadPart == nil || hooks.Complete == nil {
		return fmt.Errorf("%w: incomplete multipart hooks", ErrInvalidUpload)
	}
	if partSize <= 0 {
		partSize = CloudMultipartPartSize
	}
	uploadID, err := hooks.Initiate(ctx)
	if err != nil {
		return err
	}
	completed := false
	defer func() {
		if err != nil && !completed && hooks.Abort != nil {
			abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			if abortErr := hooks.Abort(abortCtx, uploadID); abortErr != nil {
				err = errors.Join(err, fmt.Errorf("filesystem: abort multipart: %w", abortErr))
			}
			cancel()
		}
	}()
	buf := make([]byte, partSize)
	var parts []multipartPart
	uploaded := int64(0)
	for partNumber := 1; ; partNumber++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if partNumber > 10000 {
			return fmt.Errorf("%w: multipart upload exceeds 10000 parts", ErrInvalidUpload)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := io.ReadFull(r, buf)
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return readErr
		}
		if n > 0 && size >= 0 && uploaded+int64(n) > size {
			return fmt.Errorf("%w: upload exceeds declared size %d", ErrSizeMismatch, size)
		}
		if n > 0 {
			var etag string
			var lastErr error
			for attempt := 1; attempt <= cloudPartMaxAttempts; attempt++ {
				if err := ctx.Err(); err != nil {
					lastErr = err
					break
				}
				etag, lastErr = hooks.UploadPart(ctx, uploadID, partNumber, buf[:n])
				if lastErr == nil {
					break
				}
			}
			if lastErr != nil {
				return lastErr
			}
			parts = append(parts, multipartPart{Number: partNumber, ETag: etag})
			uploaded += int64(n)
		}
		if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if size >= 0 && uploaded != size {
		return fmt.Errorf("%w: streamed %d bytes, declared size %d", ErrSizeMismatch, uploaded, size)
	}
	if len(parts) == 0 {
		return fmt.Errorf("%w: multipart upload requires at least one byte", ErrInvalidUpload)
	}
	if err := hooks.Complete(ctx, uploadID, parts); err != nil {
		return err
	}
	completed = true
	return nil
}
