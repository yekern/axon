package assemble

import (
	"reflect"

	"github.com/yekern/axon/cache"
)

// sameInstance reports whether a and b refer to the same dynamic value without
// panicking on non-comparable interface implementations.
func sameInstance(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() || !va.Type().Comparable() {
		return false
	}
	return va.Interface() == vb.Interface()
}

func closeCacheBackend(cl cache.CacheInterface) {
	switch x := cl.(type) {
	case nil:
	case interface{ Close() }:
		x.Close()
	case interface{ Close() error }:
		_ = x.Close()
	}
}
