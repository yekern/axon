package cache

import "context"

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
