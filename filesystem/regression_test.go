//go:build !axon_core && !axon_no_s3 && !axon_no_oss && !axon_no_cos && !axon_no_obs && !axon_no_kodo

package filesystem

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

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
}

func readLocal(t *testing.T, l *local, key string) string {
	t.Helper()
	rc, err := l.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("Get(%q): %v", key, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("ReadAll(%q): %v", key, err)
	}
	return string(b)
}

func assertNoTempFiles(t *testing.T, root string) {
	t.Helper()
	err := filepath.Walk(root, func(p string, info os.FileInfo, werr error) error {
		if werr != nil {
			if os.IsNotExist(werr) {
				return nil
			}
			return werr
		}
		if strings.HasPrefix(filepath.Base(p), tempFilePrefix) {
			t.Errorf("temp file left behind: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk root for temp files: %v", err)
	}
}

func TestLocalRootSafeSymlinkEscapes(t *testing.T) {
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
	if err := l.Put(ctx, "inside.txt", strings.NewReader("abc"), 3); err != nil {
		t.Fatalf("Put inside: %v", err)
	}
	if _, err := l.Get(ctx, "link/secret.txt"); err == nil {
		t.Fatal("Get followed escaping symlink")
	}
	if _, err := l.Stat(ctx, "link/secret.txt"); err == nil {
		t.Fatal("Stat followed escaping symlink")
	}
	if err := l.Delete(ctx, "link/secret.txt"); err == nil {
		t.Fatal("Delete touched escaping symlink target")
	}
	if _, err := os.Stat(filepath.Join(outside, "secret.txt")); err != nil {
		t.Fatalf("outside file was deleted: %v", err)
	}
	if err := l.Copy(ctx, "link/secret.txt", "copy.txt"); err == nil {
		t.Fatal("Copy read escaping symlink")
	}
	if err := l.Move(ctx, "link/secret.txt", "moved.txt"); err == nil {
		t.Fatal("Move touched escaping symlink target")
	}
	if err := l.Copy(ctx, "inside.txt", "link/copied.txt"); err == nil {
		t.Fatal("Copy wrote through escaping symlink")
	}
	if err := l.Move(ctx, "inside.txt", "link/moved.txt"); err == nil {
		t.Fatal("Move wrote through escaping symlink")
	}
	if _, err := os.Stat(filepath.Join(outside, "copied.txt")); !os.IsNotExist(err) {
		t.Fatal("Copy created file outside root")
	}
	if _, err := os.Stat(filepath.Join(outside, "moved.txt")); !os.IsNotExist(err) {
		t.Fatal("Move created file outside root")
	}
	if ok, err := l.Exists(ctx, "inside.txt"); err != nil || !ok {
		t.Fatalf("inside source lost after rejected Move: %v %v", ok, err)
	}
	// Writing/copying/moving/deleting a symlink to an outside file must be
	// rejected and must not touch the outside target.
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "target-link")); err != nil {
		t.Fatal(err)
	}
	checkOutside := func(op string) {
		t.Helper()
		got, serr := os.ReadFile(filepath.Join(outside, "secret.txt"))
		if serr != nil || string(got) != "secret" {
			t.Fatalf("%s touched outside target: %q, %v", op, got, serr)
		}
	}
	if err := l.Copy(ctx, "inside.txt", "target-link"); err == nil {
		t.Fatal("Copy onto escaping symlink succeeded")
	}
	checkOutside("Copy")
	if err := l.Move(ctx, "inside.txt", "target-link"); err == nil {
		t.Fatal("Move onto escaping symlink succeeded")
	}
	checkOutside("Move")
	if err := l.Put(ctx, "target-link", strings.NewReader("new"), 3); err == nil {
		t.Fatal("Put onto escaping symlink succeeded")
	}
	checkOutside("Put")
	if err := l.Delete(ctx, "target-link"); err == nil {
		t.Fatal("Delete of escaping symlink succeeded")
	}
	checkOutside("Delete")
}

func TestLocalValidSymlinkRoot(t *testing.T) {
	realRoot := t.TempDir()
	linkRoot := filepath.Join(t.TempDir(), "objects-link")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	l := newLocalAt(config.StorageDisk{Driver: "local", Path: "/storage"}, "", linkRoot)
	ctx := context.Background()
	if err := l.Put(ctx, "a/b.txt", strings.NewReader("hello"), 5); err != nil {
		t.Fatalf("Put via symlink root: %v", err)
	}
	if got := readLocal(t, l, "a/b.txt"); got != "hello" {
		t.Fatalf("Get via symlink root = %q", got)
	}
	if err := l.Copy(ctx, "a/b.txt", "a/c.txt"); err != nil {
		t.Fatalf("Copy via symlink root: %v", err)
	}
	if err := l.Move(ctx, "a/c.txt", "a/d.txt"); err != nil {
		t.Fatalf("Move via symlink root: %v", err)
	}
	list, err := l.List(ctx, "a/", 0)
	if err != nil || len(list) != 2 {
		t.Fatalf("List via symlink root = %+v, %v; want 2 entries", list, err)
	}
	if err := l.Delete(ctx, "a/b.txt"); err != nil {
		t.Fatalf("Delete via symlink root: %v", err)
	}
}

func TestLocalSymlinkSwapCannotEscapeRoot(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "inside")
	outside := t.TempDir()
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "swap")
	if err := os.Symlink(inside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	l := newLocalAt(config.StorageDisk{Driver: "local", Path: "/storage"}, "", root)
	ctx := context.Background()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.Remove(link)
			target := inside
			if i%2 == 0 {
				target = outside
			}
			_ = os.Symlink(target, link)
		}
	}()
	for i := 0; i < 150; i++ {
		_ = l.Put(ctx, "swap/race.txt", strings.NewReader("x"), 1)
		_, _ = l.Get(ctx, "swap/race.txt")
		_ = l.Delete(ctx, "swap/race.txt")
	}
	close(stop)
	wg.Wait()
	if _, err := os.Stat(filepath.Join(outside, "race.txt")); !os.IsNotExist(err) {
		t.Fatal("symlink swap allowed write outside root")
	}
}

type failingReader struct {
	data []byte
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if len(r.data) > 0 {
		n := copy(p, r.data)
		r.data = r.data[n:]
		return n, nil
	}
	return 0, r.err
}

type cancelOnRead struct {
	data   []byte
	cancel context.CancelFunc
	done   bool
}

func (r *cancelOnRead) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	if !r.done {
		r.done = true
		r.cancel()
	}
	return n, nil
}

func TestLocalPutAtomicValidation(t *testing.T) {
	l := testLocal(t)
	ctx := context.Background()
	if err := l.Put(ctx, "object.txt", strings.NewReader("old"), 3); err != nil {
		t.Fatal(err)
	}

	if err := l.Put(ctx, "object.txt", strings.NewReader("x"), -1); err == nil {
		t.Fatal("negative size should be rejected")
	}
	if got := readLocal(t, l, "object.txt"); got != "old" {
		t.Fatalf("negative-size Put changed old object: %q", got)
	}
	if err := l.Put(ctx, "object.txt", strings.NewReader("new"), 10); err == nil {
		t.Fatal("short reader should fail size validation")
	}
	if got := readLocal(t, l, "object.txt"); got != "old" {
		t.Fatalf("short Put changed old object: %q", got)
	}
	if err := l.Put(ctx, "object.txt", strings.NewReader("longer"), 2); err == nil {
		t.Fatal("overlong reader should fail size validation")
	}
	if got := readLocal(t, l, "object.txt"); got != "old" {
		t.Fatalf("overlong Put changed old object: %q", got)
	}
	if err := l.Put(ctx, "object.txt", &failingReader{data: []byte("part"), err: errors.New("read failed")}, 10); err == nil {
		t.Fatal("reader failure should fail Put")
	}
	if got := readLocal(t, l, "object.txt"); got != "old" {
		t.Fatalf("reader failure changed old object: %q", got)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := l.Put(canceledCtx, "object.txt", strings.NewReader("new"), 3); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled Put err = %v, want context.Canceled", err)
	}
	if got := readLocal(t, l, "object.txt"); got != "old" {
		t.Fatalf("canceled Put changed old object: %q", got)
	}

	midCtx, cancelMid := context.WithCancel(ctx)
	if err := l.Put(midCtx, "object.txt", &cancelOnRead{data: []byte("new"), cancel: cancelMid}, 3); !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-copy canceled Put err = %v, want context.Canceled", err)
	}
	if got := readLocal(t, l, "object.txt"); got != "old" {
		t.Fatalf("mid-copy canceled Put changed old object: %q", got)
	}
	assertNoTempFiles(t, l.dir)

	if err := l.Put(ctx, "object.txt", strings.NewReader("newer"), 5); err != nil {
		t.Fatalf("successful Put: %v", err)
	}
	if got := readLocal(t, l, "object.txt"); got != "newer" {
		t.Fatalf("object = %q, want newer", got)
	}
	if err := l.Put(ctx, "empty.txt", strings.NewReader(""), 0); err != nil {
		t.Fatalf("zero-size Put: %v", err)
	}
	assertNoTempFiles(t, l.dir)
}

func TestLocalCopyAtomicAndContext(t *testing.T) {
	l := testLocal(t)
	ctx := context.Background()
	if err := l.Put(ctx, "src.txt", strings.NewReader("data"), 4); err != nil {
		t.Fatal(err)
	}
	if err := l.Put(ctx, "dst.txt", strings.NewReader("old"), 3); err != nil {
		t.Fatal(err)
	}
	if err := l.Copy(ctx, "src.txt", "dst.txt"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if got := readLocal(t, l, "dst.txt"); got != "data" {
		t.Fatalf("copied content = %q", got)
	}
	if err := l.Copy(ctx, "missing.txt", "dst.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Copy missing err = %v, want ErrNotFound", err)
	}
	if got := readLocal(t, l, "dst.txt"); got != "data" {
		t.Fatalf("failed Copy changed destination: %q", got)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := l.Copy(canceled, "src.txt", "dst.txt"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Copy err = %v, want context.Canceled", err)
	}
	if got := readLocal(t, l, "dst.txt"); got != "data" {
		t.Fatalf("canceled Copy changed destination: %q", got)
	}
	assertNoTempFiles(t, l.dir)
}

func TestLocalACLAndContentTypeContract(t *testing.T) {
	l := testLocal(t)
	ctx := context.Background()
	if err := l.Put(ctx, "acl.txt", strings.NewReader("x"), 1, WithACL("private")); err == nil || !strings.Contains(err.Error(), "ACL") {
		t.Fatalf("WithACL error = %v, want explicit ACL unsupported error", err)
	}
	if err := l.Put(ctx, "ct.txt", strings.NewReader("x"), 1, WithContentType("text/plain")); err == nil || !strings.Contains(err.Error(), "content-type") {
		t.Fatalf("WithContentType error = %v, want explicit unsupported error", err)
	}
	if ok, err := l.Exists(ctx, "acl.txt"); err != nil || ok {
		t.Fatalf("rejected ACL Put created object: %v %v", ok, err)
	}
	withACL := newLocalAt(config.StorageDisk{Driver: "local", Path: "/storage", ACL: "private"}, "", t.TempDir())
	if err := withACL.Put(ctx, "x.txt", strings.NewReader("x"), 1); err == nil || !strings.Contains(err.Error(), "ACL") {
		t.Fatalf("configured ACL Put error = %v, want unsupported error", err)
	}
	if _, err := (localDriver{}).Open(config.StorageDisk{Driver: "local", ACL: "private"}, ""); err == nil || !strings.Contains(err.Error(), "ACL") {
		t.Fatalf("localDriver.Open with ACL err = %v, want unsupported error", err)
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
