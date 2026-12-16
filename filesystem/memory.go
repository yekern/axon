package filesystem

import (
	"bytes"
	"context"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// memory is a no-AK fallback for the cloud drivers: it stores objects in a
// process-local map so a disk declared in config without credentials still
// satisfies the Storage interface in local development and in unit tests
// (tasks.md T11 "无 AK 时 mock"). It is never used when credentials are set.
type memory struct {
	domain string

	mu      sync.RWMutex
	objects map[string]memObject
}

type memObject struct {
	data        []byte
	contentType string
	modified    time.Time
}

func newMemory(domain string) *memory {
	return &memory{domain: domain, objects: make(map[string]memObject)}
}

func (m *memory) Put(_ context.Context, key string, r io.Reader, _ int64, opts ...PutOption) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	o := resolvePutOptions(opts)
	m.mu.Lock()
	m.objects[key] = memObject{data: data, contentType: o.ContentType, modified: time.Now()}
	m.mu.Unlock()
	return nil
}

func (m *memory) Get(_ context.Context, key string) (io.ReadCloser, error) {
	m.mu.RLock()
	obj, ok := m.objects[key]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(obj.data)), nil
}

func (m *memory) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	delete(m.objects, key)
	m.mu.Unlock()
	return nil
}

func (m *memory) Exists(ctx context.Context, key string) (bool, error) {
	_, err := m.Stat(ctx, key)
	if err == ErrNotFound {
		return false, nil
	}
	return err == nil, err
}

func (m *memory) Stat(_ context.Context, key string) (FileInfo, error) {
	m.mu.RLock()
	obj, ok := m.objects[key]
	m.mu.RUnlock()
	if !ok {
		return FileInfo{}, ErrNotFound
	}
	return FileInfo{Key: key, ContentType: obj.contentType, Size: int64(len(obj.data)), LastModified: obj.modified}, nil
}

func (m *memory) List(_ context.Context, prefix string, limit int) ([]FileInfo, error) {
	m.mu.RLock()
	var out []FileInfo
	for key, obj := range m.objects {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		out = append(out, FileInfo{Key: key, ContentType: obj.contentType, Size: int64(len(obj.data)), LastModified: obj.modified})
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memory) Copy(_ context.Context, src, dst string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[src]
	if !ok {
		return ErrNotFound
	}
	m.objects[dst] = obj
	return nil
}

func (m *memory) Move(_ context.Context, src, dst string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[src]
	if !ok {
		return ErrNotFound
	}
	delete(m.objects, src)
	m.objects[dst] = obj
	return nil
}

func (m *memory) URL(_ context.Context, key string) string {
	if m.domain == "" {
		return ""
	}
	return "https://" + strings.TrimSuffix(m.domain, "/") + "/" + escapeKey(key)
}

func (m *memory) SignedURL(context.Context, string, time.Duration) (string, error) {
	return "", ErrUnsupported
}

func (m *memory) UploadURL(context.Context, string, time.Duration) (string, error) {
	return "", ErrUnsupported
}
