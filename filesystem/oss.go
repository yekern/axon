//go:build !axon_core

package filesystem

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/aliyun/aliyun-oss-go-sdk/oss"

	"github.com/yekern/axon/config"
)

// ossStorage drives Aliyun OSS. The client is created lazily (no connection at
// construction); the first operation dials the endpoint.
type ossStorage struct {
	bucket   *oss.Bucket
	endpoint string
	domain   string
	acl      string
}

func newOSS(d config.StorageDisk) (Storage, error) {
	if m, ok, err := mockIfNoAK(d); ok {
		return m, nil
	} else if err != nil {
		return nil, err
	}
	if d.Endpoint == "" || d.Bucket == "" {
		return nil, errors.New("oss: endpoint and bucket are required")
	}
	// Normalize to a bare host and force HTTPS (storage.md: OSS is HTTPS-only;
	// use_ssl is ignored).
	host := strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(d.Endpoint), "https://"), "http://"), "/")
	client, err := oss.New("https://"+host, d.AccessKey, d.SecretKey, oss.HTTPClient(newCloudHTTPClient()))
	if err != nil {
		return nil, fmt.Errorf("oss: %w", err)
	}
	b, err := client.Bucket(d.Bucket)
	if err != nil {
		return nil, fmt.Errorf("oss: %w", err)
	}
	return &ossStorage{bucket: b, endpoint: host, domain: d.Domain, acl: d.ACL}, nil
}

// ossDriver registers the Aliyun OSS backend.
type ossDriver struct{}

func (ossDriver) Name() string { return "oss" }
func (ossDriver) Open(cfg config.StorageDisk, _ string) (Storage, error) {
	return newOSS(cfg)
}

func (o *ossStorage) Put(_ context.Context, key string, r io.Reader, size int64, opts ...PutOption) error {
	p := resolvePutOptions(opts)
	if p.ACL == "" {
		p.ACL = o.acl
	}
	var oo []oss.Option
	if p.ContentType != "" {
		oo = append(oo, oss.ContentType(p.ContentType))
	}
	if p.ACL != "" {
		oo = append(oo, oss.ObjectACL(oss.ACLType(p.ACL)))
	}
	if size >= 0 {
		oo = append(oo, oss.ContentLength(size))
	}
	return o.bucket.PutObject(key, r, oo...)
}

func (o *ossStorage) Get(_ context.Context, key string) (io.ReadCloser, error) {
	rc, err := o.bucket.GetObject(key)
	if err != nil {
		return nil, normalizeOSSNotFound(err)
	}
	return rc, nil
}

func (o *ossStorage) Delete(_ context.Context, key string) error {
	return normalizeOSSNotFound(o.bucket.DeleteObject(key))
}

func (o *ossStorage) Exists(ctx context.Context, key string) (bool, error) {
	ok, err := o.bucket.IsObjectExist(key)
	return ok, err
}

func (o *ossStorage) Stat(_ context.Context, key string) (FileInfo, error) {
	meta, err := o.bucket.GetObjectMeta(key)
	if err != nil {
		return FileInfo{}, normalizeOSSNotFound(err)
	}
	var mod time.Time
	if lm := meta.Get("Last-Modified"); lm != "" {
		mod, _ = time.Parse(time.RFC1123, lm)
	}
	return FileInfo{
		Key:          key,
		ETag:         strings.Trim(meta.Get("ETag"), `"`),
		ContentType:  meta.Get("Content-Type"),
		Size:         parseIntHeader(meta.Get("Content-Length")),
		LastModified: mod,
	}, nil
}

func (o *ossStorage) List(_ context.Context, prefix string, limit int) ([]FileInfo, error) {
	var out []FileInfo
	marker := ""
	for {
		var opts []oss.Option
		opts = append(opts, oss.Prefix(prefix))
		page := 1000
		if limit > 0 {
			if rem := limit - len(out); rem < page {
				page = rem
				if page < 1 {
					break
				}
			}
		}
		opts = append(opts, oss.MaxKeys(page))
		if marker != "" {
			opts = append(opts, oss.Marker(marker))
		}
		res, err := o.bucket.ListObjects(opts...)
		if err != nil {
			return nil, normalizeOSSNotFound(err)
		}
		for _, obj := range res.Objects {
			out = append(out, FileInfo{Key: obj.Key, ETag: strings.Trim(obj.ETag, `"`), Size: obj.Size, LastModified: obj.LastModified})
		}
		if !res.IsTruncated || res.NextMarker == "" || (limit > 0 && len(out) >= limit) {
			break
		}
		marker = res.NextMarker
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (o *ossStorage) Copy(_ context.Context, src, dst string) error {
	_, err := o.bucket.CopyObject(src, dst)
	return normalizeOSSNotFound(err)
}

func (o *ossStorage) Move(ctx context.Context, src, dst string) error {
	if err := o.Copy(ctx, src, dst); err != nil {
		return err
	}
	return o.Delete(ctx, src)
}

func (o *ossStorage) URL(_ context.Context, key string) string {
	if o.domain != "" {
		return "https://" + strings.TrimPrefix(strings.TrimPrefix(strings.TrimSuffix(o.domain, "/"), "https://"), "http://") + "/" + escapeKey(key)
	}
	return "https://" + o.bucket.BucketName + "." + o.endpoint + "/" + escapeKey(key)
}

func (o *ossStorage) SignedURL(_ context.Context, key string, ttl time.Duration) (string, error) {
	if err := validateTTL(ttl); err != nil {
		return "", err
	}
	return o.bucket.SignURL(key, oss.HTTPGet, int64(ttl.Seconds()))
}

func (o *ossStorage) UploadURL(_ context.Context, key string, ttl time.Duration) (string, error) {
	if err := validateTTL(ttl); err != nil {
		return "", err
	}
	return o.bucket.SignURL(key, oss.HTTPPut, int64(ttl.Seconds()))
}

// normalizeOSSNotFound maps OSS "NoSuchKey"/"NoSuchBucket" to ErrNotFound.
func normalizeOSSNotFound(err error) error {
	if err == nil {
		return nil
	}
	var svc oss.ServiceError
	if errors.As(err, &svc) {
		if svc.Code == "NoSuchKey" || svc.Code == "NoSuchBucket" || svc.StatusCode == 404 {
			return ErrNotFound
		}
	}
	return err
}
