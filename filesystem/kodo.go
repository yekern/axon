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
	"github.com/qiniu/go-sdk/v7/storage"

	"github.com/yekern/axon/config"
)

// kodoDriver drives Qiniu Kodo. Download and signed URLs require a bound
// domain (Kodo serves objects through a user domain); without one, Get and
// SignedURL return an error and the caller degrades to a server-side proxy.
type kodoDriver struct {
	mac      *auth.Credentials
	manager  *storage.BucketManager
	uploader *storage.FormUploader
	bucket   string
	domain   string
}

func newKodo(d config.StorageDisk) (Storage, error) {
	if m, ok := mockIfNoAK(d); ok {
		return m, nil
	}
	if d.Bucket == "" {
		return nil, errors.New("kodo: bucket is required")
	}
	mac := auth.New(d.AccessKey, d.SecretKey)
	cfg := storage.NewConfig()
	cfg.UseHTTPS = true // Kodo is HTTPS-only; use_ssl is ignored (storage.md §3)
	return &kodoDriver{
		mac:      mac,
		manager:  storage.NewBucketManager(mac, cfg),
		uploader: storage.NewFormUploader(cfg),
		bucket:   d.Bucket,
		domain:   d.Domain,
	}, nil
}

func (k *kodoDriver) Put(ctx context.Context, key string, r io.Reader, size int64, opts ...PutOption) error {
	p := resolvePutOptions(opts)
	policy := storage.PutPolicy{Scope: k.bucket + ":" + key, Expires: 3600}
	token := policy.UploadToken(k.mac)
	var extra *storage.PutExtra
	if p.ContentType != "" {
		extra = &storage.PutExtra{MimeType: p.ContentType}
	}
	var ret storage.PutRet
	return k.uploader.Put(ctx, &ret, token, key, r, size, extra)
}

func (k *kodoDriver) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if k.domain == "" {
		return nil, errors.New("kodo: domain is required to download objects")
	}
	u := storage.MakePrivateURL(k.mac, k.domain, key, time.Now().Add(time.Hour).Unix())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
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

func (k *kodoDriver) Delete(_ context.Context, key string) error {
	return k.manager.Delete(k.bucket, key)
}

func (k *kodoDriver) Exists(ctx context.Context, key string) (bool, error) {
	_, err := k.Stat(ctx, key)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (k *kodoDriver) Stat(_ context.Context, key string) (FileInfo, error) {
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

func (k *kodoDriver) List(_ context.Context, prefix string, limit int) ([]FileInfo, error) {
	entries, _, _, _, err := k.manager.ListFiles(k.bucket, prefix, "", "", limit)
	if err != nil {
		return nil, err
	}
	out := make([]FileInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, FileInfo{
			Key:          e.Key,
			ETag:         e.Hash,
			ContentType:  e.MimeType,
			Size:         e.Fsize,
			LastModified: kodoTime(e.PutTime),
		})
	}
	return out, nil
}

func (k *kodoDriver) Copy(_ context.Context, src, dst string) error {
	return k.manager.Copy(k.bucket, src, k.bucket, dst, true)
}

func (k *kodoDriver) Move(_ context.Context, src, dst string) error {
	return k.manager.Move(k.bucket, src, k.bucket, dst, true)
}

func (k *kodoDriver) URL(_ context.Context, key string) string {
	if k.domain == "" {
		return ""
	}
	return "https://" + strings.TrimSuffix(k.domain, "/") + "/" + key
}

func (k *kodoDriver) SignedURL(_ context.Context, key string, ttl time.Duration) (string, error) {
	if k.domain == "" {
		return "", errors.New("kodo: domain is required to sign URLs")
	}
	return storage.MakePrivateURL(k.mac, k.domain, key, time.Now().Add(ttl).Unix()), nil
}

func (k *kodoDriver) UploadURL(context.Context, string, time.Duration) (string, error) {
	// Kodo direct upload uses an upload token (form POST), not a presigned URL.
	return "", ErrUnsupported
}

// kodoTime converts Kodo's PutTime (100ns units; the low 7 bits are dropped to
// get a Unix second) to a time.Time.
func kodoTime(putTime int64) time.Time {
	if putTime == 0 {
		return time.Time{}
	}
	return time.Unix(putTime>>7, 0)
}
