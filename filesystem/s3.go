//go:build (!axon_core && !axon_no_s3) || axon_s3

package filesystem

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/encrypt"

	"github.com/yekern/axon/config"
)

// s3 drives any S3-compatible endpoint (AWS, MinIO, …) via minio-go.
// The client is created without connecting; the first operation dials the
// endpoint, so an unreachable bucket never blocks startup.
type s3 struct {
	client *minio.Client
	bucket string
	acl    string
	domain string
}

func newS3(d config.StorageDisk) (*s3, error) {
	if d.Endpoint == "" {
		return nil, errors.New("s3: endpoint is required")
	}
	if d.Bucket == "" {
		return nil, errors.New("s3: bucket is required")
	}
	client, err := minio.New(d.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(d.AccessKey, d.SecretKey, ""),
		Secure: d.UseSSL,
		Region: d.Region,
	})
	if err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}
	return &s3{client: client, bucket: d.Bucket, acl: d.ACL, domain: d.Domain}, nil
}

// s3Driver registers the AWS S3 backend.
type s3Driver struct{}

func (s3Driver) Name() string { return "s3" }
func (s3Driver) Open(cfg config.StorageDisk, _ string) (Storage, error) {
	return newS3(cfg)
}

func (s *s3) Put(ctx context.Context, key string, r io.Reader, size int64, opts ...PutOption) error {
	caps, _ := DriverCapabilities("s3")
	plan, err := prepareCloudPut(ctx, key, r, size, opts, s.acl, caps)
	if err != nil {
		return err
	}
	mu := minio.PutObjectOptions{ContentType: plan.ContentType}
	if plan.Encryption == "AES256" {
		mu.ServerSideEncryption = encrypt.NewSSE()
	}
	if plan.Multipart {
		mu.PartSize = uint64(CloudMultipartPartSize)
	} else {
		mu.DisableMultipart = true
	}
	_, err = s.client.PutObject(ctx, s.bucket, plan.Key, plan.Reader, plan.Size, mu)
	return normalizeS3Err(err)
}

func (s *s3) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, normalizeS3Err(err)
	}
	// GetObject is lazy — the request fires on first read. Stat first so a
	// missing key surfaces as ErrNotFound here, not a deferred read error.
	if _, err := obj.Stat(); err != nil {
		obj.Close()
		return nil, normalizeS3Err(err)
	}
	return obj, nil
}

func (s *s3) Delete(ctx context.Context, key string) error {
	return normalizeS3Err(s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{}))
}

func (s *s3) Exists(ctx context.Context, key string) (bool, error) {
	_, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if err == nil {
		return true, nil
	}
	if isS3NotFound(err) {
		return false, nil
	}
	return false, normalizeS3Err(err)
}

func (s *s3) Stat(ctx context.Context, key string) (FileInfo, error) {
	info, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		return FileInfo{}, normalizeS3Err(err)
	}
	return FileInfo{
		Key:          info.Key,
		ETag:         strings.Trim(info.ETag, `"`),
		ContentType:  info.ContentType,
		Size:         info.Size,
		LastModified: info.LastModified,
	}, nil
}

func (s *s3) List(ctx context.Context, prefix string, limit int) ([]FileInfo, error) {
	// Cancelable child context: an early break (limit reached) must stop the
	// producer goroutine instead of leaving it blocked on a send.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var out []FileInfo
	for obj := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if obj.Err != nil {
			return nil, normalizeS3Err(obj.Err)
		}
		out = append(out, FileInfo{
			Key:          obj.Key,
			ETag:         strings.Trim(obj.ETag, `"`),
			ContentType:  obj.ContentType,
			Size:         obj.Size,
			LastModified: obj.LastModified,
		})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *s3) Copy(ctx context.Context, src, dst string) error {
	_, err := s.client.CopyObject(ctx,
		minio.CopyDestOptions{Bucket: s.bucket, Object: dst},
		minio.CopySrcOptions{Bucket: s.bucket, Object: src},
	)
	return normalizeS3Err(err)
}

func (s *s3) Move(ctx context.Context, src, dst string) error {
	if err := s.Copy(ctx, src, dst); err != nil {
		return err
	}
	return s.Delete(ctx, src)
}

func (s *s3) URL(_ context.Context, key string) string {
	if s.domain != "" {
		return "https://" + normalizeDomain(s.domain) + "/" + escapeKey(key)
	}
	// Path-style default (MinIO). AWS users should set `domain` for the
	// virtual-hosted/CDN form.
	client := s.client
	endpoint := client.EndpointURL()
	scheme := endpoint.Scheme
	return fmt.Sprintf("%s://%s/%s/%s", scheme, endpoint.Host, s.bucket, escapeKey(key))
}

func (s *s3) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if err := validateTTL(ttl); err != nil {
		return "", err
	}
	u, err := s.client.PresignedGetObject(ctx, s.bucket, key, ttl, nil)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (s *s3) UploadURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if err := validateTTL(ttl); err != nil {
		return "", err
	}
	u, err := s.client.PresignedPutObject(ctx, s.bucket, key, ttl)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// isS3NotFound reports whether err is an S3 404 (NoSuchKey/NoSuchBucket).
func isS3NotFound(err error) bool {
	var resp minio.ErrorResponse
	if errors.As(err, &resp) {
		return resp.StatusCode == 404 || resp.Code == "NoSuchKey" || resp.Code == "NoSuchBucket"
	}
	return false
}

// normalizeS3Err maps a not-found response to ErrNotFound and passes the rest
// through.
func normalizeS3Err(err error) error {
	if err == nil {
		return nil
	}
	if isS3NotFound(err) {
		return ErrNotFound
	}
	return err
}
