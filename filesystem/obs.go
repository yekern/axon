//go:build !axon_core

package filesystem

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/huaweicloud/huaweicloud-sdk-go-obs/obs"

	"github.com/yekern/axon/config"
)

// obsStorage drives Huawei OBS.
type obsStorage struct {
	client   *obs.ObsClient
	bucket   string
	endpoint string
	domain   string
	acl      string
}

func newOBS(d config.StorageDisk) (Storage, error) {
	if m, ok, err := mockIfNoAK(d); ok {
		return m, nil
	} else if err != nil {
		return nil, err
	}
	if d.Endpoint == "" || d.Bucket == "" {
		return nil, errors.New("obs: endpoint and bucket are required")
	}
	host := strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(d.Endpoint), "https://"), "http://"), "/")
	client, err := obs.New(d.AccessKey, d.SecretKey, "https://"+host,
		// Let the SDK construct its client so redirect signing/CheckRedirect
		// semantics stay intact while reusing the framework's bounded transport.
		obs.WithHttpTransport(newCloudTransport()),
		obs.WithConnectTimeout(10),
		obs.WithHeaderTimeout(30),
		obs.WithSocketTimeout(30),
		obs.WithIdleConnTimeout(90),
	)
	if err != nil {
		return nil, fmt.Errorf("obs: %w", err)
	}
	return &obsStorage{client: client, bucket: d.Bucket, endpoint: host, domain: d.Domain, acl: d.ACL}, nil
}

// obsDriver registers the Huawei OBS backend.
type obsDriver struct{}

func (obsDriver) Name() string { return "obs" }
func (obsDriver) Open(cfg config.StorageDisk, _ string) (Storage, error) {
	return newOBS(cfg)
}

func (o *obsStorage) Put(ctx context.Context, key string, r io.Reader, size int64, opts ...PutOption) error {
	p := resolvePutOptions(opts)
	if p.ACL == "" {
		p.ACL = o.acl
	}
	input := &obs.PutObjectInput{
		Bucket:        o.bucket,
		Key:           key,
		Body:          r,
		ContentType:   p.ContentType,
		ContentLength: size,
	}
	if p.ACL != "" {
		input.ACL = obs.AclType(p.ACL)
	}
	_, err := o.client.PutObject(input)
	return normalizeOBSErr(err)
}

func (o *obsStorage) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	out, err := o.client.GetObject(&obs.GetObjectInput{Bucket: o.bucket, Key: key})
	if err != nil {
		return nil, normalizeOBSErr(err)
	}
	return out.Body, nil
}

func (o *obsStorage) Delete(ctx context.Context, key string) error {
	_, err := o.client.DeleteObject(&obs.DeleteObjectInput{Bucket: o.bucket, Key: key})
	return normalizeOBSErr(err)
}

func (o *obsStorage) Exists(ctx context.Context, key string) (bool, error) {
	_, err := o.client.HeadObject(&obs.HeadObjectInput{Bucket: o.bucket, Key: key})
	if err == nil {
		return true, nil
	}
	if isOBSNotFound(err) {
		return false, nil
	}
	return false, normalizeOBSErr(err)
}

func (o *obsStorage) Stat(ctx context.Context, key string) (FileInfo, error) {
	resp, err := o.client.HeadObject(&obs.HeadObjectInput{Bucket: o.bucket, Key: key})
	if err != nil {
		return FileInfo{}, normalizeOBSErr(err)
	}
	h := resp.ResponseHeaders
	return FileInfo{
		Key:          key,
		ETag:         strings.Trim(headerVal(h, "ETag"), `"`),
		ContentType:  headerVal(h, "Content-Type"),
		Size:         parseIntHeader(headerVal(h, "Content-Length")),
		LastModified: parseLastModified(headerVal(h, "Last-Modified")),
	}, nil
}

func (o *obsStorage) List(ctx context.Context, prefix string, limit int) ([]FileInfo, error) {
	res := make([]FileInfo, 0)
	marker := ""
	for {
		page := 1000
		if limit > 0 {
			if rem := limit - len(res); rem < page {
				page = rem
				if page < 1 {
					break
				}
			}
		}
		out, err := o.client.ListObjects(&obs.ListObjectsInput{
			Bucket:  o.bucket,
			Prefix:  prefix,
			Marker:  marker,
			MaxKeys: page,
		})
		if err != nil {
			return nil, normalizeOBSErr(err)
		}
		for _, obj := range out.Contents {
			res = append(res, FileInfo{Key: obj.Key, ETag: strings.Trim(obj.ETag, `"`), Size: obj.Size, LastModified: obj.LastModified})
		}
		if !out.IsTruncated || (limit > 0 && len(res) >= limit) {
			break
		}
		next := out.NextMarker
		if next == "" && len(out.Contents) > 0 {
			next = out.Contents[len(out.Contents)-1].Key
		}
		if next == "" || next == marker {
			break
		}
		marker = next
	}
	return res, nil
}

func (o *obsStorage) Copy(ctx context.Context, src, dst string) error {
	_, err := o.client.CopyObject(&obs.CopyObjectInput{
		Bucket:           o.bucket,
		Key:              dst,
		CopySourceBucket: o.bucket,
		CopySourceKey:    src,
	})
	return normalizeOBSErr(err)
}

func (o *obsStorage) Move(ctx context.Context, src, dst string) error {
	if err := o.Copy(ctx, src, dst); err != nil {
		return err
	}
	return o.Delete(ctx, src)
}

func (o *obsStorage) URL(_ context.Context, key string) string {
	if o.domain != "" {
		return "https://" + strings.TrimPrefix(strings.TrimPrefix(strings.TrimSuffix(o.domain, "/"), "https://"), "http://") + "/" + escapeKey(key)
	}
	return "https://" + o.bucket + "." + o.endpoint + "/" + escapeKey(key)
}

func (o *obsStorage) SignedURL(_ context.Context, key string, ttl time.Duration) (string, error) {
	if err := validateTTL(ttl); err != nil {
		return "", err
	}
	out, err := o.client.CreateSignedUrl(&obs.CreateSignedUrlInput{
		Method:  obs.HttpMethodGet,
		Bucket:  o.bucket,
		Key:     key,
		Expires: int(ttl.Seconds()),
	})
	if err != nil {
		return "", err
	}
	return out.SignedUrl, nil
}

func (o *obsStorage) UploadURL(_ context.Context, key string, ttl time.Duration) (string, error) {
	if err := validateTTL(ttl); err != nil {
		return "", err
	}
	out, err := o.client.CreateSignedUrl(&obs.CreateSignedUrlInput{
		Method:  obs.HttpMethodPut,
		Bucket:  o.bucket,
		Key:     key,
		Expires: int(ttl.Seconds()),
	})
	if err != nil {
		return "", err
	}
	return out.SignedUrl, nil
}

// isOBSNotFound reports whether err is an OBS 404.
func isOBSNotFound(err error) bool {
	if obsErr, ok := err.(obs.ObsError); ok {
		return obsErr.StatusCode == http.StatusNotFound
	}
	return false
}

func normalizeOBSErr(err error) error {
	if err == nil {
		return nil
	}
	if isOBSNotFound(err) {
		return ErrNotFound
	}
	return err
}
