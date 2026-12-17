package cache

import (
	"context"
	"fmt"
)

// ReadStatus classifies a cache read result without conflating a true miss,
// a corrupt payload, and a backend outage.
type ReadStatus uint8

const (
	// ReadMiss means the key is absent or expired.
	ReadMiss ReadStatus = iota
	// ReadHit means Value is the decoded cached value.
	ReadHit
	// ReadCorrupt means the key existed but its payload could not be decoded.
	// Built-in backends delete the undecodable entry on a best-effort basis;
	// legacy ErrorAwareCache reads report corrupt payloads as a miss.
	ReadCorrupt
	// ReadUnavailable means the backend could not be reached or queried.
	ReadUnavailable
)

func (s ReadStatus) String() string {
	switch s {
	case ReadMiss:
		return "miss"
	case ReadHit:
		return "hit"
	case ReadCorrupt:
		return "corrupt"
	case ReadUnavailable:
		return "unavailable"
	default:
		return fmt.Sprintf("status(%d)", uint8(s))
	}
}

// ReadResult is the next-generation cache read result. Status is authoritative;
// Err is populated for ReadUnavailable (backend failure) and ReadCorrupt
// (decode failure) as diagnostic detail.
type ReadResult struct {
	Status ReadStatus
	Value  any
	Err    error
}

// Found reports whether the read returned a usable cached value.
func (r ReadResult) Found() bool { return r.Status == ReadHit }

// Miss reports whether the key was absent/expired.
func (r ReadResult) Miss() bool { return r.Status == ReadMiss }

// Corrupt reports whether an existing key could not be decoded.
func (r ReadResult) Corrupt() bool { return r.Status == ReadCorrupt }

// Unavailable reports whether the backend failed to serve the read.
func (r ReadResult) Unavailable() bool { return r.Status == ReadUnavailable }

// ErrorAwareReader is the next-generation read contract implemented by all
// built-in backends and by LegacyCacheAdapter. It distinguishes hit, miss,
// corrupt and unavailable results and lets callers choose per-consumer policy.
type ErrorAwareReader interface {
	GetResult(ctx context.Context, key string) ReadResult
	GetAndDeleteResult(ctx context.Context, key string) ReadResult
	HasResult(ctx context.Context, key string) (bool, error)
}

// LegacyCacheAdapter adapts a legacy CacheInterface (and optionally its old
// ErrorAwareCache methods) to ErrorAwareReader. It embeds the wrapped cache so
// all writes and administrative operations pass through unchanged.
type LegacyCacheAdapter struct {
	CacheInterface
}

// AsErrorAwareReader returns c unchanged when it already implements
// ErrorAwareReader, otherwise wraps it in LegacyCacheAdapter.
func AsErrorAwareReader(c CacheInterface) ErrorAwareReader {
	if c == nil {
		return nil
	}
	if r, ok := c.(ErrorAwareReader); ok {
		return r
	}
	return LegacyCacheAdapter{CacheInterface: c}
}

func (a LegacyCacheAdapter) GetResult(ctx context.Context, key string) ReadResult {
	return legacyGetResult(ctx, a.CacheInterface, key)
}

func (a LegacyCacheAdapter) GetAndDeleteResult(ctx context.Context, key string) ReadResult {
	return legacyGetAndDeleteResult(ctx, a.CacheInterface, key)
}

func (a LegacyCacheAdapter) HasResult(ctx context.Context, key string) (bool, error) {
	return legacyHasResult(ctx, a.CacheInterface, key)
}

// Legacy ErrorAwareCache methods derive from the result contract so callers
// using the old interface keep miss-only corrupt semantics and error returns.

func (a LegacyCacheAdapter) GetWithError(ctx context.Context, key string) (any, bool, error) {
	r := a.GetResult(ctx, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

func (a LegacyCacheAdapter) GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error) {
	r := a.GetAndDeleteResult(ctx, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

func (a LegacyCacheAdapter) HasWithError(ctx context.Context, key string) (bool, error) {
	return a.HasResult(ctx, key)
}

func legacyGetResult(ctx context.Context, c CacheInterface, key string) ReadResult {
	if c == nil {
		return ReadResult{Status: ReadMiss}
	}
	if r, ok := c.(ErrorAwareReader); ok {
		return r.GetResult(ctx, key)
	}
	if ec, ok := c.(ErrorAwareCache); ok {
		v, found, err := ec.GetWithError(ctx, key)
		if err != nil {
			return ReadResult{Status: ReadUnavailable, Err: err}
		}
		if found {
			return ReadResult{Status: ReadHit, Value: v}
		}
		return ReadResult{Status: ReadMiss}
	}
	v, found := c.Get(ctx, key)
	if found {
		return ReadResult{Status: ReadHit, Value: v}
	}
	return ReadResult{Status: ReadMiss}
}

func legacyGetAndDeleteResult(ctx context.Context, c CacheInterface, key string) ReadResult {
	if c == nil {
		return ReadResult{Status: ReadMiss}
	}
	if r, ok := c.(ErrorAwareReader); ok {
		return r.GetAndDeleteResult(ctx, key)
	}
	if ec, ok := c.(ErrorAwareCache); ok {
		v, found, err := ec.GetAndDeleteWithError(ctx, key)
		if err != nil {
			return ReadResult{Status: ReadUnavailable, Err: err}
		}
		if found {
			return ReadResult{Status: ReadHit, Value: v}
		}
		return ReadResult{Status: ReadMiss}
	}
	v, found := c.GetAndDelete(ctx, key)
	if found {
		return ReadResult{Status: ReadHit, Value: v}
	}
	return ReadResult{Status: ReadMiss}
}

func legacyHasResult(ctx context.Context, c CacheInterface, key string) (bool, error) {
	if c == nil {
		return false, nil
	}
	if r, ok := c.(ErrorAwareReader); ok {
		return r.HasResult(ctx, key)
	}
	if ec, ok := c.(ErrorAwareCache); ok {
		return ec.HasWithError(ctx, key)
	}
	return c.Has(ctx, key), nil
}

// Fetch reads key using the best available capability: ErrorAwareReader, then
// legacy ErrorAwareCache, then CacheInterface.
func Fetch(ctx context.Context, c CacheInterface, key string) ReadResult {
	if c == nil {
		return ReadResult{Status: ReadMiss}
	}
	if r, ok := c.(ErrorAwareReader); ok {
		return r.GetResult(ctx, key)
	}
	return legacyGetResult(ctx, c, key)
}

// FetchAndDelete atomically consumes key using the best available capability.
func FetchAndDelete(ctx context.Context, c CacheInterface, key string) ReadResult {
	if c == nil {
		return ReadResult{Status: ReadMiss}
	}
	if r, ok := c.(ErrorAwareReader); ok {
		return r.GetAndDeleteResult(ctx, key)
	}
	return legacyGetAndDeleteResult(ctx, c, key)
}
