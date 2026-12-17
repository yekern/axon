package filesystem

import (
	"context"
	"errors"
	"fmt"
	"io"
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

// local stores objects under a fixed directory and serves them under a URL
// prefix (path). Keys are cleaned and validated to stay inside dir.
type local struct {
	dir     string // on-disk root
	path    string // URL prefix, default /storage
	baseURL string // public base URL (app.url)
}

func newLocal(d config.StorageDisk, baseURL string) *local {
	return newLocalAt(d, baseURL, defaultBaseDir)
}

// localDriver registers the local disk backend.
type localDriver struct{}

func (localDriver) Name() string { return "local" }
func (localDriver) Open(cfg config.StorageDisk, baseURL string) (Storage, error) {
	return newLocal(cfg, baseURL), nil
}

// newLocalAt builds a local driver rooted at dir (tests use a temp dir).
func newLocalAt(d config.StorageDisk, baseURL, dir string) *local {
	path := d.Path
	if path == "" {
		path = "/storage"
	}
	path = "/" + strings.Trim(path, "/")
	return &local{dir: dir, path: path, baseURL: strings.TrimSuffix(baseURL, "/")}
}

// resolve cleans the key and verifies it stays within baseDir, rejecting
// absolute paths, ".." traversal, and symlinks that escape the root
// (storage.md §2).
func (l *local) resolve(key string) (string, error) {
	if key == "" {
		return "", errors.New("storage: empty key")
	}
	clean := filepath.Clean(key)
	if clean == "." || clean == ".." || filepath.IsAbs(clean) ||
		clean == ".."+string(filepath.Separator) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("storage: path traversal in key %q", key)
	}
	root, err := filepath.Abs(l.dir)
	if err != nil {
		return "", err
	}
	if realRoot, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = realRoot
	}
	cur := root
	parts := strings.Split(clean, string(filepath.Separator))
	for i, part := range parts {
		next := filepath.Join(cur, part)
		info, lerr := os.Lstat(next)
		if os.IsNotExist(lerr) {
			// Nothing below this point exists yet, so no further symlink can
			// redirect the path; join the remaining lexical segments.
			rest := append([]string{next}, parts[i+1:]...)
			full := filepath.Join(rest...)
			if !withinRoot(root, full) {
				return "", fmt.Errorf("storage: path traversal in key %q", key)
			}
			return full, nil
		}
		if lerr != nil {
			return "", lerr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, rerr := filepath.EvalSymlinks(next)
			if rerr != nil {
				return "", fmt.Errorf("storage: symlink %q cannot be resolved", key)
			}
			if !withinRoot(root, resolved) {
				return "", fmt.Errorf("storage: path escapes root via symlink %q", key)
			}
			cur = resolved
			continue
		}
		cur = next
	}
	if !withinRoot(root, cur) {
		return "", fmt.Errorf("storage: path escapes root %q", key)
	}
	return cur, nil
}

func withinRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func (l *local) Put(_ context.Context, key string, r io.Reader, _ int64, opts ...PutOption) error {
	full, err := l.resolve(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	f, err := os.Create(full)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		os.Remove(full)
		return err
	}
	return f.Close()
}

func (l *local) Get(_ context.Context, key string) (io.ReadCloser, error) {
	full, err := l.resolve(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return f, nil
}

func (l *local) Delete(_ context.Context, key string) error {
	full, err := l.resolve(key)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (l *local) Exists(_ context.Context, key string) (bool, error) {
	_, err := l.Stat(context.Background(), key)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (l *local) Stat(_ context.Context, key string) (FileInfo, error) {
	full, err := l.resolve(key)
	if err != nil {
		return FileInfo{}, err
	}
	info, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return FileInfo{}, ErrNotFound
		}
		return FileInfo{}, err
	}
	return FileInfo{Key: key, Size: info.Size(), LastModified: info.ModTime()}, nil
}

func (l *local) List(_ context.Context, prefix string, limit int) ([]FileInfo, error) {
	// Reject a prefix that would escape the root (same rules as resolve, but
	// a prefix may be empty and need not name an existing object).
	if prefix != "" {
		clean := filepath.Clean(prefix)
		if clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("storage: path traversal in prefix %q", prefix)
		}
	}
	var out []FileInfo
	// Resolve a symlinked root before walking, and skip symlink entries that
	// resolve outside the root (matching resolve()'s containment rule).
	root, err := filepath.Abs(l.dir)
	if err != nil {
		return nil, err
	}
	if realRoot, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = realRoot
	}
	err = filepath.Walk(root, func(p string, fi os.FileInfo, werr error) error {
		if werr != nil {
			return werr
		}
		if fi.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if !strings.HasPrefix(key, prefix) {
			return nil
		}
		size, mod := fi.Size(), fi.ModTime()
		if fi.Mode()&os.ModeSymlink != 0 {
			real, err := filepath.EvalSymlinks(p)
			if err != nil || !withinRoot(root, real) {
				return nil
			}
			info, err := os.Stat(real)
			if err != nil || info.IsDir() {
				return nil
			}
			size, mod = info.Size(), info.ModTime()
		}
		out = append(out, FileInfo{Key: key, Size: size, LastModified: mod})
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
	s, err := l.resolve(src)
	if err != nil {
		return err
	}
	d, err := l.resolve(dst)
	if err != nil {
		return err
	}
	if s == d {
		return nil // copying an object onto itself is a no-op
	}
	if err := os.MkdirAll(filepath.Dir(d), 0o755); err != nil {
		return err
	}
	in, err := os.Open(s)
	if err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	defer in.Close()
	out, err := os.Create(d)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(d)
		return err
	}
	return out.Close()
}

func (l *local) Move(_ context.Context, src, dst string) error {
	s, err := l.resolve(src)
	if err != nil {
		return err
	}
	d, err := l.resolve(dst)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(d), 0o755); err != nil {
		return err
	}
	if err := os.Rename(s, d); err != nil {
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
