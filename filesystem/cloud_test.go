//go:build !axon_core && !axon_no_s3 && !axon_no_oss && !axon_no_cos && !axon_no_obs && !axon_no_kodo

package filesystem

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/config"
)

// TestOSS: no AK → memory mock walks the interface; with AK → real client
// constructs (lazily, no connection) and URL generation is correct.
func TestS3PresignTTLValidation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></LocationConstraint>`))
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	s, err := newS3(config.StorageDisk{Driver: "s3", Endpoint: host, Bucket: "bucket", AccessKey: "AK", SecretKey: "SK", UseSSL: false})
	if err != nil {
		t.Fatalf("newS3: %v", err)
	}
	ctx := context.Background()
	for _, ttl := range []time.Duration{0, -time.Second, 500 * time.Millisecond, maxSignedTTL + time.Second} {
		if _, err := s.SignedURL(ctx, "k", ttl); err == nil || !strings.Contains(err.Error(), "presign ttl") {
			t.Fatalf("SignedURL ttl=%s err=%v, want presign ttl validation error", ttl, err)
		}
		if _, err := s.UploadURL(ctx, "k", ttl); err == nil || !strings.Contains(err.Error(), "presign ttl") {
			t.Fatalf("UploadURL ttl=%s err=%v, want presign ttl validation error", ttl, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid presign TTL reached SDK/network %d times", calls.Load())
	}
	if _, err := s.SignedURL(ctx, "k", maxSignedTTL); err != nil {
		t.Fatalf("max valid TTL rejected: %v", err)
	}
}

func TestOSS(t *testing.T) {
	// mock path (no AK)
	s, err := newOSS(config.StorageDisk{Driver: "oss", Bucket: "mybucket", Endpoint: "oss-cn.aliyuncs.com", Domain: "cdn.example.com"})
	if err != nil {
		t.Fatalf("newOSS mock: %v", err)
	}
	if _, ok := s.(*memory); !ok {
		t.Fatalf("newOSS without AK = %T, want *memory", s)
	}
	roundTrip(t, s)
	if got := s.URL(context.Background(), "k.txt"); got != "https://cdn.example.com/k.txt" {
		t.Fatalf("mock URL = %q", got)
	}
	// endpoint with a scheme is normalized (no double scheme in URLs)
	withScheme, err := newOSS(config.StorageDisk{Driver: "oss", Bucket: "mybucket", Endpoint: "https://oss-cn-hangzhou.aliyuncs.com", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatalf("newOSS with scheme: %v", err)
	}
	if got := withScheme.URL(context.Background(), "k.txt"); got != "https://mybucket.oss-cn-hangzhou.aliyuncs.com/k.txt" {
		t.Fatalf("oss URL with scheme = %q", got)
	}

	// real path (with AK) — no connection at construction
	real, err := newOSS(config.StorageDisk{Driver: "oss", Bucket: "mybucket", Endpoint: "oss-cn.aliyuncs.com", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatalf("newOSS real: %v", err)
	}
	if _, ok := real.(*ossStorage); !ok {
		t.Fatalf("newOSS with AK = %T, want *ossStorage", real)
	}
	if got := real.URL(context.Background(), "k.txt"); got != "https://mybucket.oss-cn.aliyuncs.com/k.txt" {
		t.Fatalf("oss URL = %q", got)
	}
}

func TestCOS(t *testing.T) {
	s, err := newCOS(config.StorageDisk{Driver: "cos", Bucket: "b", Region: "ap-shanghai", Domain: "cdn.example.com"})
	if err != nil {
		t.Fatalf("newCOS mock: %v", err)
	}
	if _, ok := s.(*memory); !ok {
		t.Fatalf("newCOS without AK = %T, want *memory", s)
	}
	roundTrip(t, s)

	real, err := newCOS(config.StorageDisk{Driver: "cos", Bucket: "b", Region: "ap-shanghai", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatalf("newCOS real: %v", err)
	}
	if _, ok := real.(*cosStorage); !ok {
		t.Fatalf("newCOS with AK = %T, want *cosStorage", real)
	}
	if got := real.URL(context.Background(), "k.txt"); got != "https://b.cos.ap-shanghai.myqcloud.com/k.txt" {
		t.Fatalf("cos URL = %q", got)
	}
	// missing region is a config error, not a silent mock
	if _, err := newCOS(config.StorageDisk{Driver: "cos", Bucket: "b", AccessKey: "AK", SecretKey: "SK"}); err == nil {
		t.Fatal("newCOS without region succeeded, want error")
	}
}

func TestOBS(t *testing.T) {
	s, err := newOBS(config.StorageDisk{Driver: "obs", Bucket: "b", Endpoint: "obs.cn-north-4.myhuaweicloud.com", Domain: "cdn.example.com"})
	if err != nil {
		t.Fatalf("newOBS mock: %v", err)
	}
	if _, ok := s.(*memory); !ok {
		t.Fatalf("newOBS without AK = %T, want *memory", s)
	}
	roundTrip(t, s)

	real, err := newOBS(config.StorageDisk{Driver: "obs", Bucket: "b", Endpoint: "obs.cn-north-4.myhuaweicloud.com", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatalf("newOBS real: %v", err)
	}
	if _, ok := real.(*obsStorage); !ok {
		t.Fatalf("newOBS with AK = %T, want *obsStorage", real)
	}
	if got := real.URL(context.Background(), "k.txt"); got != "https://b.obs.cn-north-4.myhuaweicloud.com/k.txt" {
		t.Fatalf("obs URL = %q", got)
	}
}

func TestKodo(t *testing.T) {
	s, err := newKodo(config.StorageDisk{Driver: "kodo", Bucket: "b", Domain: "cdn.example.com"})
	if err != nil {
		t.Fatalf("newKodo mock: %v", err)
	}
	if _, ok := s.(*memory); !ok {
		t.Fatalf("newKodo without AK = %T, want *memory", s)
	}
	roundTrip(t, s)

	real, err := newKodo(config.StorageDisk{Driver: "kodo", Bucket: "b", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatalf("newKodo real: %v", err)
	}
	k, ok := real.(*kodoStorage)
	if !ok {
		t.Fatalf("newKodo with AK = %T, want *kodoStorage", real)
	}
	// Kodo needs a bound domain for download/signed URLs
	if got := k.URL(context.Background(), "k.txt"); got != "" {
		t.Fatalf("kodo URL without domain = %q, want empty", got)
	}
	if _, err := k.SignedURL(context.Background(), "k.txt", 60*time.Second); err == nil {
		t.Fatal("kodo SignedURL without domain succeeded, want error")
	}
	if _, err := k.UploadURL(context.Background(), "k.txt", 60*time.Second); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("kodo UploadURL err = %v, want ErrUnsupported", err)
	}
	// missing bucket is a config error
	if _, err := newKodo(config.StorageDisk{Driver: "kodo", AccessKey: "AK", SecretKey: "SK"}); err == nil {
		t.Fatal("newKodo without bucket succeeded, want error")
	}
	// signed URLs carry https:// and escape keys
	kd, err := newKodo(config.StorageDisk{Driver: "kodo", Bucket: "b", AccessKey: "AK", SecretKey: "SK", Domain: "https://cdn.example.com"})
	if err != nil {
		t.Fatalf("newKodo with domain: %v", err)
	}
	signed, err := kd.SignedURL(context.Background(), "a b.txt", 60*time.Second)
	if err != nil || !strings.HasPrefix(signed, "https://cdn.example.com/") || !strings.Contains(signed, "a%20b.txt") {
		t.Fatalf("kodo signed URL = %q, %v", signed, err)
	}
}

// customDriver is a user-defined disk driver injected via New (interface
// injection, no global registry).
type customDriver struct{ name string }

func (d customDriver) Name() string { return d.name }
func (d customDriver) Open(cfg config.StorageDisk, _ string) (Storage, error) {
	return newMemory(cfg.Domain), nil
}

// TestCustomDriver verifies a framework user can inject a custom disk driver
// and reach it through config.
func TestCustomDriver(t *testing.T) {
	drv := customDriver{name: "custom-mem"}
	fs, err := New(config.StorageConfig{
		Default: "custom-mem",
		Disks:   map[string]config.StorageDisk{"custom-mem": {Driver: "custom-mem", Domain: "cdn.example.com"}},
	}, "http://x", drv)
	if err != nil {
		t.Fatalf("New with custom driver: %v", err)
	}
	if _, ok := fs.Default().(*memory); !ok {
		t.Fatalf("custom driver = %T, want *memory", fs.Default())
	}
	roundTrip(t, fs.Default())
}

// roundTrip exercises the common interface: Put/Get/Delete round-trips and
// Copy/Move/List behave. Used by the mock (no-AK) paths.
func roundTrip(t *testing.T, s Storage) {
	t.Helper()
	ctx := context.Background()
	if err := s.Put(ctx, "a/b.txt", strings.NewReader("hello"), 5, WithContentType("text/plain")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	r, err := s.Get(ctx, "a/b.txt")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "hello" {
		t.Fatalf("Get = %q", got)
	}
	if fi, err := s.Stat(ctx, "a/b.txt"); err != nil || fi.Size != 5 {
		t.Fatalf("Stat = %+v, %v; want size 5", fi, err)
	}
	if ok, err := s.Exists(ctx, "a/b.txt"); err != nil || !ok {
		t.Fatalf("Exists = %v, %v", ok, err)
	}
	if u := s.URL(ctx, "a/b.txt"); u == "" {
		t.Fatal("URL returned empty")
	}
	if err := s.Copy(ctx, "a/b.txt", "a/c.txt"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if err := s.Move(ctx, "a/c.txt", "a/d.txt"); err != nil {
		t.Fatalf("Move: %v", err)
	}
	list, err := s.List(ctx, "a/", 0)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 2 { // a/b.txt + a/d.txt
		t.Fatalf("List = %d entries, want 2", len(list))
	}
	if err := s.Delete(ctx, "a/b.txt"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(ctx, "a/b.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after delete err = %v, want ErrNotFound", err)
	}
}
