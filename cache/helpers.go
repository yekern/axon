package cache

import (
	"github.com/yekern/axon/cache/internal/codec"
	"github.com/yekern/axon/cache/internal/value"
)

// Thin compatibility wrappers for in-package backends/tests; implementation
// lives in cache/internal packages.
func cloneCacheValue(v any) any { return value.Clone(v) }

func encode(v any) ([]byte, error) { return codec.Encode(v) }

func decode(b []byte) (any, error) { return codec.Decode(b) }
