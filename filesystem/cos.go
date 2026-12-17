//go:build (!axon_core && !axon_no_cos) || axon_cos

package filesystem

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tencentyun/cos-go-sdk-v5"

	"github.com/yekern/axon/config"
)

// cosStorage drives Tencent COS.
type cosStorage struct {
	client    *cos.Client
	bucketURL string
	ak, sk    string
	domain    string
	acl       string
}

func newCOS(d config.StorageDisk) (Storage, error) {
	if m, ok, err := mockIfNoAK(d); ok {
		return m, nil
	} else if err != nil {
		return nil, err
	}
	if d.Bucket == "" || d.Region == "" {
		return nil, errors.New("cos: bucket and region are required")
	}
	// Default bucket endpoint: https://<bucket>.cos.<region>.myqcloud.com
	host := d.Bucket + ".cos." + d.Region + ".myqcloud.com"
	u, err := url.Parse("https://" + host)
	if err != nil {
		return nil, fmt.Errorf("cos: %w", err)
	}
	ak, sk := diskCredentials(d) // secret_id with access_key fallback
	client := cos.NewClient(&cos.BaseURL{BucketURL: u}, &http.Client{
		Transport: &cos.AuthorizationTransport{
			SecretID:  ak,
			SecretKey: sk,
			Transport: newCloudTransport(),
		},
	})
	return &cosStorage{client: client, bucketURL: host, ak: ak, sk: sk, domain: d.Domain, acl: d.ACL}, nil
}

// cosDriver registers the Tencent COS backend.
type cosDriver struct{}

func (cosDriver) Name() string { return "cos" }
func (cosDriver) Open(cfg config.StorageDisk, _ string) (Storage, error) {
	return newCOS(cfg)
}

func (c *cosStorage) Put(ctx context.Context, key string, r io.Reader, size int64, opts ...PutOption) error {
	caps, _ := DriverCapabilities("cos")
	plan, err := prepareCloudPut(ctx, key, r, size, opts, c.acl, caps)
	if err != nil {
		return err
	}
	h := &cos.ObjectPutHeaderOptions{ContentType: plan.ContentType}
	if plan.Size >= 0 {
		h.ContentLength = plan.Size
	}
	if plan.Encryption == "AES256" {
		h.XCosServerSideEncryption = "AES256"
	}
	o := &cos.ObjectPutOptions{ObjectPutHeaderOptions: h}
	if plan.ACL != "" {
		o.ACLHeaderOptions = &cos.ACLHeaderOptions{XCosACL: plan.ACL}
	}
	if !plan.Multipart {
		_, err := c.client.Object.Put(ctx, plan.Key, plan.Reader, o)
		return normalizeCOSErr(err)
	}
	hooks := multipartHooks{
		Initiate: func(ctx context.Context) (string, error) {
			res, _, ierr := c.client.Object.InitiateMultipartUpload(ctx, plan.Key, &cos.InitiateMultipartUploadOptions{
				ACLHeaderOptions:       o.ACLHeaderOptions,
				ObjectPutHeaderOptions: h,
			})
			if ierr != nil {
				return "", normalizeCOSErr(ierr)
			}
			return res.UploadID, nil
		},
		UploadPart: func(ctx context.Context, uploadID string, partNumber int, data []byte) (string, error) {
			resp, uerr := c.client.Object.UploadPart(ctx, plan.Key, uploadID, partNumber, bytes.NewReader(data), &cos.ObjectUploadPartOptions{ContentLength: int64(len(data))})
			if uerr != nil {
				return "", normalizeCOSErr(uerr)
			}
			etag := ""
			if resp != nil {
				etag = resp.Header.Get("ETag")
			}
			return etag, nil
		},
		Complete: func(ctx context.Context, uploadID string, parts []multipartPart) error {
			cosParts := make([]cos.Object, len(parts))
			for i, p := range parts {
				cosParts[i] = cos.Object{PartNumber: p.Number, ETag: p.ETag}
			}
			_, _, cerr := c.client.Object.CompleteMultipartUpload(ctx, plan.Key, uploadID, &cos.CompleteMultipartUploadOptions{Parts: cosParts})
			return normalizeCOSErr(cerr)
		},
		Abort: func(ctx context.Context, uploadID string) error {
			_, aerr := c.client.Object.AbortMultipartUpload(ctx, plan.Key, uploadID)
			return normalizeCOSErr(aerr)
		},
	}
	return normalizeCOSErr(runMultipartUpload(ctx, plan.Reader, plan.Size, CloudMultipartPartSize, hooks))
}

func (c *cosStorage) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	resp, err := c.client.Object.Get(ctx, key, nil)
	if err != nil {
		return nil, normalizeCOSErr(err)
	}
	return resp.Body, nil
}

func (c *cosStorage) Delete(ctx context.Context, key string) error {
	_, err := c.client.Object.Delete(ctx, key)
	return normalizeCOSErr(err)
}

func (c *cosStorage) Exists(ctx context.Context, key string) (bool, error) {
	_, err := c.client.Object.Head(ctx, key, nil)
	if err == nil {
		return true, nil
	}
	if isCOSNotFound(err) {
		return false, nil
	}
	return false, normalizeCOSErr(err)
}

func (c *cosStorage) Stat(ctx context.Context, key string) (FileInfo, error) {
	resp, err := c.client.Object.Head(ctx, key, nil)
	if err != nil {
		return FileInfo{}, normalizeCOSErr(err)
	}
	return FileInfo{
		Key:          key,
		ETag:         strings.Trim(resp.Header.Get("ETag"), `"`),
		ContentType:  resp.Header.Get("Content-Type"),
		Size:         parseIntHeader(resp.Header.Get("Content-Length")),
		LastModified: parseLastModified(resp.Header.Get("Last-Modified")),
	}, nil
}

func (c *cosStorage) List(ctx context.Context, prefix string, limit int) ([]FileInfo, error) {
	out := make([]FileInfo, 0)
	marker := ""
	for {
		page := 1000
		if limit > 0 {
			if rem := limit - len(out); rem < page {
				page = rem
				if page < 1 {
					break
				}
			}
		}
		res, _, err := c.client.Bucket.Get(ctx, &cos.BucketGetOptions{Prefix: prefix, MaxKeys: page, Marker: marker})
		if err != nil {
			return nil, normalizeCOSErr(err)
		}
		for _, obj := range res.Contents {
			out = append(out, FileInfo{Key: obj.Key, ETag: strings.Trim(obj.ETag, `"`), Size: obj.Size, LastModified: parseCOSTime(obj.LastModified)})
		}
		if !res.IsTruncated || res.NextMarker == "" || (limit > 0 && len(out) >= limit) {
			break
		}
		marker = res.NextMarker
	}
	return out, nil
}

func (c *cosStorage) Copy(ctx context.Context, src, dst string) error {
	// The COS SDK URL-escapes the source key itself; passing an already escaped
	// key would double-encode it.
	srcURL := c.bucketURL + "/" + src
	_, _, err := c.client.Object.Copy(ctx, dst, srcURL, nil)
	return normalizeCOSErr(err)
}

func (c *cosStorage) Move(ctx context.Context, src, dst string) error {
	if err := c.Copy(ctx, src, dst); err != nil {
		return err
	}
	return c.Delete(ctx, src)
}

func (c *cosStorage) URL(_ context.Context, key string) string {
	if c.domain != "" {
		return "https://" + normalizeDomain(c.domain) + "/" + escapeKey(key)
	}
	return "https://" + c.bucketURL + "/" + escapeKey(key)
}

func (c *cosStorage) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if err := validateTTL(ttl); err != nil {
		return "", err
	}
	u, err := c.client.Object.GetPresignedURL(ctx, http.MethodGet, key, c.ak, c.sk, ttl, nil)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (c *cosStorage) UploadURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if err := validateTTL(ttl); err != nil {
		return "", err
	}
	u, err := c.client.Object.GetPresignedURL(ctx, http.MethodPut, key, c.ak, c.sk, ttl, nil)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// isCOSNotFound reports whether err is a COS 404.
func isCOSNotFound(err error) bool {
	return cos.IsNotFoundError(err)
}

func normalizeCOSErr(err error) error {
	if err == nil {
		return nil
	}
	if isCOSNotFound(err) {
		return ErrNotFound
	}
	return err
}

func parseCOSTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339, s)
	return t
}
