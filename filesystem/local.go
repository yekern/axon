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
const defaultBaseDir = "./storage"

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
// absolute paths and ".." traversal (storage.md §2).
func (l *local) resolve(key string) (string, error) {
	if key == "" {
		return "", errors.New("storage: empty key")
	}
	clean := filepath.Clean(key)
	if clean == "." || clean == ".." || filepath.IsAbs(clean) ||
		clean == ".."+string(filepath.Separator) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("storage: path traversal in key %q", key)
	}
	return filepath.Join(l.dir, clean), nil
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
	var out []FileInfo
	root := filepath.Join(l.dir, prefix)
	info, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		// A prefix pointing at a single file: return it alone.
		fi, err := l.Stat(context.Background(), prefix)
		if err != nil {
			return nil, err
		}
		return []FileInfo{fi}, nil
	}
	err = filepath.Walk(root, func(p string, fi os.FileInfo, werr error) error {
		if werr != nil {
			return werr
		}
		if fi.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(l.dir, p)
		if err != nil {
			return err
		}
		out = append(out, FileInfo{Key: filepath.ToSlash(rel), Size: fi.Size(), LastModified: fi.ModTime()})
		if limit > 0 && len(out) >= limit {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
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
	return l.baseURL + l.path + "/" + key
}

func (l *local) SignedURL(context.Context, string, time.Duration) (string, error) {
	return "", ErrUnsupported
}

func (l *local) UploadURL(context.Context, string, time.Duration) (string, error) {
	return "", ErrUnsupported
}
