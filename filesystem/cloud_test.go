package filesystem

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yekern/axon/config"
)

// testDriverSeq makes each TestRegisterDriver run use a unique name, since the
// registry is process-global and duplicate registration panics.
var testDriverSeq atomic.Int64

// TestOSS: no AK → memory mock walks the interface; with AK → real client
// constructs (lazily, no connection) and URL generation is correct.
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

	// real path (with AK) — no connection at construction
	real, err := newOSS(config.StorageDisk{Driver: "oss", Bucket: "mybucket", Endpoint: "oss-cn.aliyuncs.com", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatalf("newOSS real: %v", err)
	}
	if _, ok := real.(*ossDriver); !ok {
		t.Fatalf("newOSS with AK = %T, want *ossDriver", real)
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
	if _, ok := real.(*cosDriver); !ok {
		t.Fatalf("newCOS with AK = %T, want *cosDriver", real)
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
	if _, ok := real.(*obsDriver); !ok {
		t.Fatalf("newOBS with AK = %T, want *obsDriver", real)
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
	k, ok := real.(*kodoDriver)
	if !ok {
		t.Fatalf("newKodo with AK = %T, want *kodoDriver", real)
	}
	// Kodo needs a bound domain for download/signed URLs
	if got := k.URL(context.Background(), "k.txt"); got != "" {
		t.Fatalf("kodo URL without domain = %q, want empty", got)
	}
	if _, err := k.SignedURL(context.Background(), "k.txt", 60); err == nil {
		t.Fatal("kodo SignedURL without domain succeeded, want error")
	}
	if _, err := k.UploadURL(context.Background(), "k.txt", 60); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("kodo UploadURL err = %v, want ErrUnsupported", err)
	}
	// missing bucket is a config error
	if _, err := newKodo(config.StorageDisk{Driver: "kodo", AccessKey: "AK", SecretKey: "SK"}); err == nil {
		t.Fatal("newKodo without bucket succeeded, want error")
	}
}

// TestRegisterDriver verifies a framework user can inject a custom disk
// driver and reach it through config (the registry lookup in newDisk).
func TestRegisterDriver(t *testing.T) {
	name := fmt.Sprintf("custom-mem-%d", testDriverSeq.Add(1))
	RegisterDriver(name, func(d config.StorageDisk, _ string) (Storage, error) {
		return newMemory(d.Domain), nil
	})

	s, err := newDisk(config.StorageDisk{Driver: name, Domain: "cdn.example.com"}, "http://x")
	if err != nil {
		t.Fatalf("newDisk custom: %v", err)
	}
	if _, ok := s.(*memory); !ok {
		t.Fatalf("custom driver = %T, want *memory", s)
	}
	roundTrip(t, s)

	// duplicate registration is a programming error
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("RegisterDriver duplicate did not panic")
			}
		}()
		RegisterDriver(name, func(config.StorageDisk, string) (Storage, error) { return nil, nil })
	}()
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
