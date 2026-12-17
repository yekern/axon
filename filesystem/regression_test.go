package filesystem

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yekern/axon/config"
)

func TestCheckProductionRequiresS3Credentials(t *testing.T) {
	cfg := config.StorageConfig{
		Default: "s3",
		Disks: map[string]config.StorageDisk{
			"s3": {Driver: "s3", Endpoint: "s3.amazonaws.com", Bucket: "b"},
		},
	}
	if err := CheckProduction(cfg, "production"); err == nil {
		t.Fatal("production s3 disk without credentials should be rejected")
	}
	disk := cfg.Disks["s3"]
	disk.AccessKey, disk.SecretKey = "ak", "sk"
	cfg.Disks["s3"] = disk
	if err := CheckProduction(cfg, "production"); err != nil {
		t.Fatalf("production s3 disk with credentials rejected: %v", err)
	}
}

func TestCloudTransportHasTimeouts(t *testing.T) {
	tr := newCloudTransport()
	if tr.DialContext == nil || tr.TLSHandshakeTimeout <= 0 || tr.ResponseHeaderTimeout <= 0 || tr.IdleConnTimeout <= 0 {
		t.Fatalf("cloud transport missing timeouts: %+v", tr)
	}
}

func TestLocalRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	l := newLocalAt(config.StorageDisk{Driver: "local", Path: "/storage"}, "", root)
	ctx := context.Background()
	if _, err := l.Get(ctx, "link/secret.txt"); err == nil {
		t.Fatal("Get followed a symlink outside the root")
	}
	if err := l.Put(ctx, "link/escape.txt", strings.NewReader("x"), 1); err == nil {
		t.Fatal("Put followed a symlink outside the root")
	}
	if _, err := os.Stat(filepath.Join(outside, "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("write escaped the root: %v", err)
	}
}

func TestLocalDefaultRootDoesNotOverlapRuntimeData(t *testing.T) {
	root, err := filepath.Abs(defaultBaseDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, runtimePath := range []string{"storage/app.db", "./storage/logs/app.log"} {
		abs, err := filepath.Abs(runtimePath)
		if err != nil {
			t.Fatal(err)
		}
		if withinRoot(root, abs) {
			t.Fatalf("local object root %q overlaps runtime path %q", root, abs)
		}
	}
	l := newLocal(config.StorageDisk{Driver: "local", Path: "/storage"}, "https://example.com")
	if l.dir != defaultBaseDir || l.path != "/storage" {
		t.Fatalf("newLocal = dir:%q path:%q, want dir:%q path:/storage", l.dir, l.path, defaultBaseDir)
	}
}

func TestLocalListSymlinkRootAndEscapingEntries(t *testing.T) {
	realRoot := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(realRoot, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(realRoot, "escape")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	linkRoot := filepath.Join(t.TempDir(), "storage-link")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	l := newLocalAt(config.StorageDisk{Driver: "local", Path: "/storage"}, "", linkRoot)
	got, err := l.List(context.Background(), "", 100)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 1 || got[0].Key != "a.txt" {
		t.Fatalf("List symlink root = %+v, want only a.txt", got)
	}
	if _, err := l.List(context.Background(), "escape/", 100); err != nil {
		t.Fatal(err)
	}
	if _, err := newLocalAt(config.StorageDisk{Driver: "local", Path: "/storage"}, "", realRoot).
		SignedURL(context.Background(), "a.txt", 500*time.Millisecond); err == nil {
		t.Fatal("sub-second presign TTL should be rejected")
	}
}

func TestURLEscapesSchemeBearingDomain(t *testing.T) {
	ctx := context.Background()
	s, err := newS3(config.StorageDisk{Driver: "s3", Endpoint: "s3.amazonaws.com", Bucket: "b", Domain: "https://cdn.example.com/"})
	if err != nil {
		t.Fatalf("newS3: %v", err)
	}
	if got := s.URL(ctx, "a b.txt"); got != "https://cdn.example.com/a%20b.txt" {
		t.Fatalf("s3 URL = %q", got)
	}
	m := newMemory("https://cdn.example.com/")
	if got := m.URL(ctx, "a b.txt"); got != "https://cdn.example.com/a%20b.txt" {
		t.Fatalf("memory URL = %q", got)
	}
}
