package assemble

import (
	"testing"

	"github.com/yekern/axon/cache"
)

type nonComparableValue struct{ parts []string }

type closeTrackingCache struct {
	cache.CacheInterface
	closed *bool
}

func (c closeTrackingCache) Close() { *c.closed = true }

func TestSameInstance(t *testing.T) {
	if !sameInstance(nil, nil) {
		t.Fatal("nil values should be same instance")
	}
	if sameInstance(nil, 1) || sameInstance(1, nil) {
		t.Fatal("nil and non-nil should differ")
	}
	if !sameInstance("a", "a") || sameInstance("a", "b") {
		t.Fatal("comparable values should compare by value")
	}
	if sameInstance(nonComparableValue{}, nonComparableValue{}) {
		t.Fatal("non-comparable values must not panic or report equality")
	}
}

func TestCloseCacheBackend(t *testing.T) {
	closed := false
	closeCacheBackend(closeTrackingCache{closed: &closed})
	if !closed {
		t.Fatal("cache Close method was not invoked")
	}
	closeCacheBackend(nil)
}
