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

func testLocal(t *testing.T) *local {
	t.Helper()
	return newLocalAt(config.StorageDisk{Driver: "local", Path: "/storage"}, "http://localhost:8080", t.TempDir())
}

func TestLocal(t *testing.T) {
	l := testLocal(t)
	ctx := context.Background()

	if err := l.Put(ctx, "a/b.txt", strings.NewReader("hello"), 5); err != nil {
		t.Fatalf("Put: %v", err)
	}

	r, err := l.Get(ctx, "a/b.txt")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "hello" {
		t.Fatalf("Get content = %q, want %q", got, "hello")
	}

	if ok, err := l.Exists(ctx, "a/b.txt"); err != nil || !ok {
		t.Fatalf("Exists = %v, %v; want true, nil", ok, err)
	}

	fi, err := l.Stat(ctx, "a/b.txt")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if fi.Size != 5 {
		t.Fatalf("Stat size = %d, want 5", fi.Size)
	}

	if err := l.Delete(ctx, "a/b.txt"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if ok, err := l.Exists(ctx, "a/b.txt"); err != nil || ok {
		t.Fatalf("Exists after delete = %v, %v; want false, nil", ok, err)
	}
	if _, err := l.Get(ctx, "a/b.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after delete err = %v, want ErrNotFound", err)
	}
}

func TestPathTraversal(t *testing.T) {
	l := testLocal(t)
	ctx := context.Background()

	for _, key := range []string{"../etc/passwd", "/etc/passwd", "a/../../x", ".."} {
		if err := l.Put(ctx, key, strings.NewReader("x"), 1); err == nil {
			t.Fatalf("Put(%q) succeeded, want traversal error", key)
		}
		if _, err := l.Get(ctx, key); err == nil {
			t.Fatalf("Get(%q) succeeded, want traversal error", key)
		}
	}
	// A clean, in-root key still works.
	if err := l.Put(ctx, "ok.txt", strings.NewReader("x"), 1); err != nil {
		t.Fatalf("Put(ok.txt): %v", err)
	}

	// List must reject traversal prefixes too (not just Put/Get).
	for _, prefix := range []string{"../", "../../etc", ".."} {
		if _, err := l.List(ctx, prefix, 0); err == nil {
			t.Fatalf("List(%q) succeeded, want traversal error", prefix)
		}
	}
}

func TestDiskSwitch(t *testing.T) {
	dir := t.TempDir()
	_ = dir
	cfg := config.StorageConfig{
		Default: "local",
		Disks: map[string]config.StorageDisk{
			"local": {Driver: "local", Path: "/storage"},
			"s3":    {Driver: "s3", Endpoint: "127.0.0.1:9000", Bucket: "b", UseSSL: false},
		},
	}
	fs, err := New(cfg, "http://localhost:8080")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if fs.Default() == nil {
		t.Fatal("Default() = nil")
	}
	if _, ok := fs.Default().(*local); !ok {
		t.Fatalf("Default() type = %T, want *local", fs.Default())
	}
	s3disk, err := fs.Disk("s3")
	if err != nil {
		t.Fatalf("Disk(s3): %v", err)
	}
	if _, ok := s3disk.(*s3); !ok {
		t.Fatalf("Disk(s3) type = %T, want *s3", s3disk)
	}
	if _, err := fs.Disk("missing"); err == nil {
		t.Fatal("Disk(missing) succeeded, want error")
	}
	names := fs.Names()
	if len(names) != 2 || names[0] != "local" || names[1] != "s3" {
		t.Fatalf("Names() = %v, want [local s3]", names)
	}
}

func TestURL(t *testing.T) {
	l := testLocal(t)
	if got := l.URL(context.Background(), "a/b.txt"); got != "http://localhost:8080/storage/a/b.txt" {
		t.Fatalf("local URL = %q", got)
	}

	s, err := newS3(config.StorageDisk{Driver: "s3", Endpoint: "127.0.0.1:9000", Bucket: "mybucket", UseSSL: false})
	if err != nil {
		t.Fatalf("newS3: %v", err)
	}
	if got := s.URL(context.Background(), "a/b.txt"); got != "http://127.0.0.1:9000/mybucket/a/b.txt" {
		t.Fatalf("s3 path-style URL = %q", got)
	}

	sd, err := newS3(config.StorageDisk{Driver: "s3", Endpoint: "s3.amazonaws.com", Bucket: "mybucket", UseSSL: true, Domain: "cdn.example.com"})
	if err != nil {
		t.Fatalf("newS3 domain: %v", err)
	}
	if got := sd.URL(context.Background(), "a/b.txt"); got != "https://cdn.example.com/a/b.txt" {
		t.Fatalf("s3 domain URL = %q", got)
	}
}

func TestSignedURL(t *testing.T) {
	// PresignedGetObject issues one bucket-location lookup before computing the
	// signature locally; mock only that call.
	var locationCalled atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		locationCalled.Store(true)
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></LocationConstraint>`))
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	s, err := newS3(config.StorageDisk{Driver: "s3", Endpoint: host, Bucket: "mybucket", AccessKey: "AK", SecretKey: "SK", UseSSL: false})
	if err != nil {
		t.Fatalf("newS3: %v", err)
	}
	u, err := s.SignedURL(context.Background(), "k", time.Minute)
	if err != nil {
		t.Fatalf("SignedURL: %v", err)
	}
	if !strings.Contains(u, "X-Amz-Signature") || !strings.Contains(u, "X-Amz-Credential") {
		t.Fatalf("SignedURL = %q, missing signature params", u)
	}
	if !locationCalled.Load() {
		t.Fatal("expected a bucket-location lookup before signing")
	}

	up, err := s.UploadURL(context.Background(), "k", time.Minute)
	if err != nil {
		t.Fatalf("UploadURL: %v", err)
	}
	if !strings.Contains(up, "X-Amz-Signature") {
		t.Fatalf("UploadURL = %q, missing signature", up)
	}
}

func TestUnsupported(t *testing.T) {
	l := testLocal(t)
	ctx := context.Background()
	if _, err := l.SignedURL(ctx, "k", time.Minute); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("local SignedURL err = %v, want ErrUnsupported", err)
	}
	if _, err := l.UploadURL(ctx, "k", time.Minute); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("local UploadURL err = %v, want ErrUnsupported", err)
	}
}

func TestCopyMove(t *testing.T) {
	l := testLocal(t)
	ctx := context.Background()

	if err := l.Put(ctx, "src.txt", strings.NewReader("data"), 4); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := l.Copy(ctx, "src.txt", "copied.txt"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	r, err := l.Get(ctx, "copied.txt")
	if err != nil {
		t.Fatalf("Get copied: %v", err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "data" {
		t.Fatalf("copied content = %q", got)
	}

	if err := l.Move(ctx, "src.txt", "moved.txt"); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if ok, _ := l.Exists(ctx, "src.txt"); ok {
		t.Fatal("src still exists after Move")
	}
	if ok, _ := l.Exists(ctx, "moved.txt"); !ok {
		t.Fatal("moved.txt missing")
	}

	if err := l.Copy(ctx, "nope.txt", "x.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Copy missing err = %v, want ErrNotFound", err)
	}
}

func TestDiskEmptySelectsDefault(t *testing.T) {
	fs, err := New(config.StorageConfig{
		Default: "local",
		Disks:   map[string]config.StorageDisk{"local": {Driver: "local", Path: "/storage"}},
	}, "http://x")
	if err != nil {
		t.Fatal(err)
	}
	d, err := fs.Disk("")
	if err != nil || d != fs.Default() {
		t.Fatalf("Disk(\"\") = %v, %v; want default disk", d, err)
	}
}

func TestLocalListSortedLimit(t *testing.T) {
	l := testLocal(t)
	ctx := context.Background()
	if err := l.Put(ctx, "a/z.txt", strings.NewReader("z"), 1); err != nil {
		t.Fatal(err)
	}
	if err := l.Put(ctx, "a-b.txt", strings.NewReader("b"), 1); err != nil {
		t.Fatal(err)
	}
	list, err := l.List(ctx, "", 1)
	if err != nil || len(list) != 1 || list[0].Key != "a-b.txt" {
		t.Fatalf("List limit=1 = %+v, %v; want lexicographically first key a-b.txt", list, err)
	}
}

func TestS3(t *testing.T) {
	if _, err := newS3(config.StorageDisk{Driver: "s3"}); err == nil {
		t.Fatal("newS3 without endpoint succeeded")
	}
	if _, err := newS3(config.StorageDisk{Driver: "s3", Endpoint: "x"}); err == nil {
		t.Fatal("newS3 without bucket succeeded")
	}
	// List against an unreachable endpoint returns an error, not a panic.
	s, err := newS3(config.StorageDisk{Driver: "s3", Endpoint: "127.0.0.1:9", Bucket: "b", UseSSL: false})
	if err != nil {
		t.Fatalf("newS3: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := s.List(ctx, "", 10); err == nil {
		t.Fatal("List against dead endpoint succeeded, want error")
	}
}
