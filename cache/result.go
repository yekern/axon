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
