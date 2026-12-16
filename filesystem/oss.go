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

// ossDriver drives Aliyun OSS. The client is created lazily (no connection at
// construction); the first operation dials the endpoint.
type ossDriver struct {
	bucket   *oss.Bucket
	endpoint string
	domain   string
}

func newOSS(d config.StorageDisk) (Storage, error) {
	if m, ok := mockIfNoAK(d); ok {
		return m, nil
	}
	if d.Endpoint == "" || d.Bucket == "" {
		return nil, errors.New("oss: endpoint and bucket are required")
	}
	client, err := oss.New(d.Endpoint, d.AccessKey, d.SecretKey)
	if err != nil {
		return nil, fmt.Errorf("oss: %w", err)
	}
	b, err := client.Bucket(d.Bucket)
	if err != nil {
		return nil, fmt.Errorf("oss: %w", err)
	}
	return &ossDriver{bucket: b, endpoint: strings.Trim(d.Endpoint, "/"), domain: d.Domain}, nil
}

func (o *ossDriver) Put(_ context.Context, key string, r io.Reader, _ int64, opts ...PutOption) error {
	p := resolvePutOptions(opts)
	var oo []oss.Option
	if p.ContentType != "" {
		oo = append(oo, oss.ContentType(p.ContentType))
	}
	return o.bucket.PutObject(key, r, oo...)
}

func (o *ossDriver) Get(_ context.Context, key string) (io.ReadCloser, error) {
	rc, err := o.bucket.GetObject(key)
	if err != nil {
		return nil, normalizeOSSNotFound(err)
	}
	return rc, nil
}

func (o *ossDriver) Delete(_ context.Context, key string) error {
	return o.bucket.DeleteObject(key)
}

func (o *ossDriver) Exists(ctx context.Context, key string) (bool, error) {
	ok, err := o.bucket.IsObjectExist(key)
	return ok, err
}

func (o *ossDriver) Stat(_ context.Context, key string) (FileInfo, error) {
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

func (o *ossDriver) List(_ context.Context, prefix string, limit int) ([]FileInfo, error) {
	res, err := o.bucket.ListObjects(oss.Prefix(prefix), oss.MaxKeys(limit))
	if err != nil {
		return nil, err
	}
	out := make([]FileInfo, 0, len(res.Objects))
	for _, obj := range res.Objects {
		out = append(out, FileInfo{Key: obj.Key, ETag: strings.Trim(obj.ETag, `"`), Size: obj.Size, LastModified: obj.LastModified})
	}
	return out, nil
}

func (o *ossDriver) Copy(_ context.Context, src, dst string) error {
	_, err := o.bucket.CopyObject(src, dst)
	return err
}

func (o *ossDriver) Move(ctx context.Context, src, dst string) error {
	if err := o.Copy(ctx, src, dst); err != nil {
		return err
	}
	return o.Delete(ctx, src)
}

func (o *ossDriver) URL(_ context.Context, key string) string {
	if o.domain != "" {
		return "https://" + strings.TrimSuffix(o.domain, "/") + "/" + key
	}
	return "https://" + o.bucket.BucketName + "." + o.endpoint + "/" + key
}

func (o *ossDriver) SignedURL(_ context.Context, key string, ttl time.Duration) (string, error) {
	return o.bucket.SignURL(key, oss.HTTPGet, int64(ttl.Seconds()))
}

func (o *ossDriver) UploadURL(_ context.Context, key string, ttl time.Duration) (string, error) {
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
