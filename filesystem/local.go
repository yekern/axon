package filesystem

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yekern/axon/config"
)

// defaultBaseDir is the fixed on-disk root for the local driver (storage.md §2).
// It is deliberately separate from runtime data under ./storage (SQLite DB and
// logs) so user-controlled object keys cannot overwrite those files.
const defaultBaseDir = "./storage/objects"

const tempFilePrefix = ".axon-tmp-"

// local stores objects under a fixed directory and serves them under a URL
// prefix (path). All filesystem access goes through os.Root so keys/paths
// cannot escape the configured root, including via symlinks swapped after
// validation.
type local struct {
	dir     string // on-disk root
	path    string // URL prefix, default /storage
	baseURL string // public base URL (app.url)
	acl     string // unsupported per-object ACL from config (rejected explicitly)
}

func newLocal(d config.StorageDisk, baseURL string) *local {
	return newLocalAt(d, baseURL, defaultBaseDir)
}

// localDriver registers the local disk backend.
type localDriver struct{}

func (localDriver) Name() string { return "local" }
func (localDriver) Open(cfg config.StorageDisk, baseURL string) (Storage, error) {
	if cfg.ACL != "" {
		return nil, errors.New("storage: local driver does not support per-object ACL; use filesystem permissions or another driver")
	}
	return newLocal(cfg, baseURL), nil
}

// newLocalAt builds a local driver rooted at dir (tests use a temp dir).
func newLocalAt(d config.StorageDisk, baseURL, dir string) *local {
	path := d.Path
	if path == "" {
		path = "/storage"
	}
	path = "/" + strings.Trim(path, "/")
	return &local{
		dir:     dir,
		path:    path,
		baseURL: strings.TrimSuffix(baseURL, "/"),
		acl:     d.ACL,
	}
}

// cleanKey validates a user key lexically before handing it to os.Root.
func cleanKey(key string) (string, error) {
	if key == "" {
		return "", errors.New("storage: empty key")
	}
	clean := filepath.Clean(key)
	if clean == "." || clean == ".." || filepath.IsAbs(clean) ||
		clean == ".."+string(filepath.Separator) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("storage: path traversal in key %q", key)
	}
	return clean, nil
}

func withinRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func contextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

// openRoot opens the configured root directory. It follows a symlinked root
// path (a valid deployment pattern) and returns a handle whose methods refuse
// escaping symlinks/relative traversal.
func (l *local) openRoot() (*os.Root, error) {
	return os.OpenRoot(l.dir)
}

// ensureRoot creates the root directory if needed before a write operation.
func (l *local) ensureRoot() (*os.Root, error) {
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return nil, err
	}
	return l.openRoot()
}

func (l *local) validatePutOptions(o PutOptions) error {
	if l.acl != "" || o.ACL != "" {
		return errors.New("storage: local driver does not support per-object ACL; use filesystem permissions or another driver")
	}
	if o.ContentType != "" {
		return errors.New("storage: local driver does not persist content-type metadata; omit WithContentType or use a cloud driver")
	}
	return nil
}

// rejectEscapingSymlink rejects a key whose final component is a symlink that
// resolves outside the root. The check is advisory for UX/backwards semantics;
// actual mutations remain root-safe via os.Root even if the link is swapped
// after this check.
func rejectEscapingSymlink(root *os.Root, key string) error {
	info, err := root.Lstat(key)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	if _, err := root.Stat(key); err != nil {
		return fmt.Errorf("storage: path escapes root via symlink %q", key)
	}
	return nil
}

// atomicWrite writes via a temp file in the same directory then renames it
// atomically over the destination. Any error/cancellation removes the temp file
// and leaves the previous object untouched.
func atomicWrite(ctx context.Context, root *os.Root, key string, write func(*os.File) error) error {
	if err := contextErr(ctx); err != nil {
		return err
	}
	if err := rejectEscapingSymlink(root, key); err != nil {
		return err
	}
	parent := filepath.Dir(key)
	if parent == "." || parent == "" {
		return atomicWriteInRoot(ctx, root, key, write)
	}
	if err := root.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	sub, err := root.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer sub.Close()
	return atomicWriteInRoot(ctx, sub, filepath.Base(key), write)
}

func atomicWriteInRoot(ctx context.Context, dir *os.Root, name string, write func(*os.File) error) error {
	tmpName, f, err := createTempFile(dir)
	if err != nil {
		return err
	}
	committed := false
	closed := false
	defer func() {
		if !closed {
			_ = f.Close()
		}
		if !committed {
			_ = dir.Remove(tmpName)
		}
	}()
	if err := contextErr(ctx); err != nil {
		return err
	}
	if err := write(f); err != nil {
		return err
	}
	if err := contextErr(ctx); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		closed = true
		return err
	}
	closed = true
	if err := dir.Rename(tmpName, name); err != nil {
		return err
	}
	committed = true
	return nil
}

func createTempFile(dir *os.Root) (string, *os.File, error) {
	for range 16 {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", nil, fmt.Errorf("storage: temp name: %w", err)
		}
		name := tempFilePrefix + hex.EncodeToString(b[:])
		f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			return name, f, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return "", nil, err
	}
	return "", nil, errors.New("storage: unable to allocate temporary file")
}

// copyExactContext copies exactly size bytes (rejecting both short and overlong
// readers) while checking ctx between chunks.
func copyExactContext(ctx context.Context, dst io.Writer, src io.Reader, size int64) (int64, error) {
	buf := make([]byte, 32*1024)
	var total int64
	for {
		if err := contextErr(ctx); err != nil {
			return total, err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if total+int64(n) > size {
				return total, fmt.Errorf("storage: size mismatch: declared %d bytes, reader has more data", size)
			}
			written, werr := dst.Write(buf[:n])
			total += int64(written)
			if werr != nil {
				return total, werr
			}
			if written != n {
				return total, io.ErrShortWrite
			}
			if err := contextErr(ctx); err != nil {
				return total, err
			}
		}
		if rerr == io.EOF {
			if total != size {
				return total, fmt.Errorf("storage: size mismatch: declared %d bytes, wrote %d", size, total)
			}
			return total, nil
		}
		if rerr != nil {
			return total, rerr
		}
	}
}

// copyContext streams src to dst while honoring ctx between chunks.
func copyContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, 32*1024)
	var total int64
	for {
		if err := contextErr(ctx); err != nil {
			return total, err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			written, werr := dst.Write(buf[:n])
			total += int64(written)
			if werr != nil {
				return total, werr
			}
			if written != n {
				return total, io.ErrShortWrite
			}
			if err := contextErr(ctx); err != nil {
				return total, err
			}
		}
		if rerr == io.EOF {
			return total, nil
		}
		if rerr != nil {
			return total, rerr
		}
	}
}

func (l *local) Put(ctx context.Context, key string, r io.Reader, size int64, opts ...PutOption) error {
	clean, err := cleanKey(key)
	if err != nil {
		return err
	}
	if err := l.validatePutOptions(resolvePutOptions(opts)); err != nil {
		return err
	}
	if size < 0 {
		return fmt.Errorf("storage: put size must not be negative: %d", size)
	}
	if r == nil {
		return errors.New("storage: put reader must not be nil")
	}
	if err := contextErr(ctx); err != nil {
		return err
	}
	root, err := l.ensureRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	return atomicWrite(ctx, root, clean, func(f *os.File) error {
		_, err := copyExactContext(ctx, f, r, size)
		return err
	})
}

func (l *local) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	clean, err := cleanKey(key)
	if err != nil {
		return nil, err
	}
	if err := contextErr(ctx); err != nil {
		return nil, err
	}
	root, err := l.openRoot()
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return f, nil
}

func (l *local) Delete(ctx context.Context, key string) error {
	clean, err := cleanKey(key)
	if err != nil {
		return err
	}
	if err := contextErr(ctx); err != nil {
		return err
	}
	root, err := l.openRoot()
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer root.Close()
	if err := rejectEscapingSymlink(root, clean); err != nil {
		return err
	}
	if err := root.Remove(clean); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (l *local) Exists(ctx context.Context, key string) (bool, error) {
	_, err := l.Stat(ctx, key)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (l *local) Stat(ctx context.Context, key string) (FileInfo, error) {
	clean, err := cleanKey(key)
	if err != nil {
		return FileInfo{}, err
	}
	if err := contextErr(ctx); err != nil {
		return FileInfo{}, err
	}
	root, err := l.openRoot()
	if err != nil {
		if os.IsNotExist(err) {
			return FileInfo{}, ErrNotFound
		}
		return FileInfo{}, err
	}
	defer root.Close()
	info, err := root.Stat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return FileInfo{}, ErrNotFound
		}
		return FileInfo{}, err
	}
	return FileInfo{Key: key, Size: info.Size(), LastModified: info.ModTime()}, nil
}

func (l *local) List(ctx context.Context, prefix string, limit int) ([]FileInfo, error) {
	if err := contextErr(ctx); err != nil {
		return nil, err
	}
	// Reject a prefix that would escape the root (same rules as key checks, but
	// a prefix may be empty and need not name an existing object).
	if prefix != "" {
		clean := filepath.Clean(prefix)
		if clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("storage: path traversal in prefix %q", prefix)
		}
	}
	root, err := l.openRoot()
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer root.Close()
	var out []FileInfo
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if err := contextErr(ctx); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		key := filepath.ToSlash(p)
		if key == "." || !strings.HasPrefix(key, prefix) {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			// Root.Stat follows links only while they stay inside the root.
			target, serr := root.Stat(p)
			if serr != nil || target.IsDir() {
				return nil
			}
			info = target
		}
		out = append(out, FileInfo{Key: key, Size: info.Size(), LastModified: info.ModTime()})
		return nil
	})
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (l *local) Copy(ctx context.Context, src, dst string) error {
	srcClean, err := cleanKey(src)
	if err != nil {
		return err
	}
	dstClean, err := cleanKey(dst)
	if err != nil {
		return err
	}
	if err := contextErr(ctx); err != nil {
		return err
	}
	if srcClean == dstClean {
		return nil // copying an object onto itself is a no-op
	}
	root, err := l.openRoot()
	if err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	defer root.Close()
	in, err := root.Open(srcClean)
	if err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	defer in.Close()
	return atomicWrite(ctx, root, dstClean, func(out *os.File) error {
		_, err := copyContext(ctx, out, in)
		return err
	})
}

func (l *local) Move(ctx context.Context, src, dst string) error {
	srcClean, err := cleanKey(src)
	if err != nil {
		return err
	}
	dstClean, err := cleanKey(dst)
	if err != nil {
		return err
	}
	if err := contextErr(ctx); err != nil {
		return err
	}
	root, err := l.openRoot()
	if err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	defer root.Close()
	if err := rejectEscapingSymlink(root, srcClean); err != nil {
		return err
	}
	if err := rejectEscapingSymlink(root, dstClean); err != nil {
		return err
	}
	if parent := filepath.Dir(dstClean); parent != "." && parent != "" {
		if err := root.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}
	if err := contextErr(ctx); err != nil {
		return err
	}
	if err := root.Rename(srcClean, dstClean); err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

func (l *local) URL(_ context.Context, key string) string {
	return l.baseURL + l.path + "/" + escapeKey(key)
}

func (l *local) SignedURL(context.Context, string, time.Duration) (string, error) {
	return "", ErrUnsupported
}

func (l *local) UploadURL(context.Context, string, time.Duration) (string, error) {
	return "", ErrUnsupported
}
