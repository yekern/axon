//go:build (!axon_core && !axon_no_kodo) || axon_kodo

package filesystem

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/qiniu/go-sdk/v7/auth"
	qiniuclient "github.com/qiniu/go-sdk/v7/client"
	"github.com/qiniu/go-sdk/v7/storage"

	"github.com/yekern/axon/config"
)

// kodoStorage drives Qiniu Kodo. Download and signed URLs require a bound
// domain (Kodo serves objects through a user domain); without one, Get and
// SignedURL return an error and the caller degrades to a server-side proxy.
type kodoResumeUploader interface {
	PutWithoutSize(ctx context.Context, ret interface{}, upToken, key string, r io.Reader, extra *storage.RputExtra) error
}

type kodoStorage struct {
	mac      *auth.Credentials
	manager  *storage.BucketManager
	uploader *storage.FormUploader
	resume   kodoResumeUploader
	client   *http.Client
	bucket   string
	domain   string
	acl      string
}

func newKodo(d config.StorageDisk) (Storage, error) {
	if m, ok, err := mockIfNoAK(d); ok {
		return m, nil
	} else if err != nil {
		return nil, err
	}
	if d.Bucket == "" {
		return nil, errors.New("kodo: bucket is required")
	}
	mac := auth.New(d.AccessKey, d.SecretKey)
	cfg := storage.NewConfig()
	cfg.UseHTTPS = true // Kodo is HTTPS-only; use_ssl is ignored (storage.md §3)
	httpClient := newCloudHTTPClient()
	clt := &qiniuclient.Client{Client: httpClient}
	return &kodoStorage{
		mac:      mac,
		manager:  storage.NewBucketManagerEx(mac, cfg, clt),
		uploader: storage.NewFormUploaderEx(cfg, clt),
		resume:   storage.NewResumeUploaderEx(cfg, clt),
		client:   httpClient,
		bucket:   d.Bucket,
		domain:   normalizeDomain(d.Domain),
		acl:      d.ACL,
	}, nil
}

// kodoDriver registers the Qiniu Kodo backend.
type kodoDriver struct{}

func (kodoDriver) Name() string { return "kodo" }
func (kodoDriver) Open(cfg config.StorageDisk, _ string) (Storage, error) {
	return newKodo(cfg)
}

func (k *kodoStorage) Put(ctx context.Context, key string, r io.Reader, size int64, opts ...PutOption) error {
	caps, _ := DriverCapabilities("kodo")
	plan, err := prepareCloudPut(ctx, key, r, size, opts, k.acl, caps)
	if err != nil {
		return err
	}
	policy := storage.PutPolicy{Scope: k.bucket + ":" + plan.Key, Expires: 3600}
	token := policy.UploadToken(k.mac)
	var ret storage.PutRet
	var errPut error
	if !plan.Multipart {
		var extra *storage.PutExtra
		if plan.ContentType != "" {
			extra = &storage.PutExtra{MimeType: plan.ContentType}
		}
		errPut = k.uploader.Put(ctx, &ret, token, plan.Key, plan.Reader, plan.Size, extra)
	} else {
		if k.resume == nil {
			return ErrUnsupported
		}
		rputExtra := &storage.RputExtra{
			MimeType: plan.ContentType,
			TryTimes: cloudPartMaxAttempts,
		}
		errPut = k.resume.PutWithoutSize(ctx, &ret, token, plan.Key, plan.Reader, rputExtra)
	}
	if errPut != nil {
		if ur, ok := plan.Reader.(*uploadReader); ok && ur.err != nil {
			return ur.err
		}
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		return errPut
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func (k *kodoStorage) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if k.domain == "" {
		return nil, errors.New("kodo: domain is required to download objects")
	}
	u := storage.MakePrivateURLv2(k.mac, "https://"+k.domain, key, time.Now().Add(time.Hour).Unix())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, ErrNotFound
	}
	if resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("kodo: download status %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func (k *kodoStorage) Delete(_ context.Context, key string) error {
	return k.manager.Delete(k.bucket, key)
}

func (k *kodoStorage) Exists(ctx context.Context, key string) (bool, error) {
	_, err := k.Stat(ctx, key)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (k *kodoStorage) Stat(_ context.Context, key string) (FileInfo, error) {
	fi, err := k.manager.Stat(k.bucket, key)
	if err != nil {
		if strings.Contains(err.Error(), "no such file") || strings.Contains(err.Error(), "404") {
			return FileInfo{}, ErrNotFound
		}
		return FileInfo{}, err
	}
	return FileInfo{
		Key:          key,
		ETag:         fi.Hash,
		ContentType:  fi.MimeType,
		Size:         fi.Fsize,
		LastModified: kodoTime(fi.PutTime),
	}, nil
}

func (k *kodoStorage) List(_ context.Context, prefix string, limit int) ([]FileInfo, error) {
	var out []FileInfo
	marker := ""
	for {
		pageLimit := 1000 // Kodo caps a page at [1,1000]
		if limit > 0 && limit < pageLimit {
			pageLimit = limit
		}
		entries, _, nextMarker, hasNext, err := k.manager.ListFiles(k.bucket, prefix, "", marker, pageLimit)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			out = append(out, FileInfo{
				Key:          e.Key,
				ETag:         e.Hash,
				ContentType:  e.MimeType,
				Size:         e.Fsize,
				LastModified: kodoTime(e.PutTime),
			})
		}
		if !hasNext || nextMarker == "" || (limit > 0 && len(out) >= limit) {
			break
		}
		marker = nextMarker
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (k *kodoStorage) Copy(_ context.Context, src, dst string) error {
	return k.manager.Copy(k.bucket, src, k.bucket, dst, true)
}

func (k *kodoStorage) Move(_ context.Context, src, dst string) error {
	return k.manager.Move(k.bucket, src, k.bucket, dst, true)
}

func (k *kodoStorage) URL(_ context.Context, key string) string {
	if k.domain == "" {
		return ""
	}
	return "https://" + k.domain + "/" + escapeKey(key)
}

func (k *kodoStorage) SignedURL(_ context.Context, key string, ttl time.Duration) (string, error) {
	if err := validateTTL(ttl); err != nil {
		return "", err
	}
	if k.domain == "" {
		return "", errors.New("kodo: domain is required to sign URLs")
	}
	return storage.MakePrivateURLv2(k.mac, "https://"+k.domain, key, time.Now().Add(ttl).Unix()), nil
}

func (k *kodoStorage) UploadURL(context.Context, string, time.Duration) (string, error) {
	// Kodo direct upload uses an upload token (form POST), not a presigned URL.
	return "", ErrUnsupported
}

// kodoTime converts Kodo's PutTime (100ns units) to a time.Time via the SDK.
func kodoTime(putTime int64) time.Time {
	return storage.ParsePutTime(putTime)
}
