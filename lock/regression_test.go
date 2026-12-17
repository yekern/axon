package lock_test

import (
	"context"
	"testing"
	"time"

	"github.com/yekern/axon/lock"
)

func TestLockKeysAreNamespacedFromCacheKeys(t *testing.T) {
	c := newMemoryCache(t)
	ctx := context.Background()
	if err := c.Set(ctx, "shared", "business-value", time.Minute); err != nil {
		t.Fatal(err)
	}
	l := lock.New(c, "shared", time.Minute)
	ok, err := l.Acquire(ctx)
	if err != nil || !ok {
		t.Fatalf("lock collided with an ordinary cache key: %v %v", ok, err)
	}
	if err := c.Set(ctx, "shared", "overwritten", time.Minute); err != nil {
		t.Fatal(err)
	}
	if ok, err := l.Renew(ctx); err != nil || !ok {
		t.Fatalf("cache write disturbed lock: %v %v", ok, err)
	}
	if ok, err := l.Release(ctx); err != nil || !ok {
		t.Fatalf("cache write disturbed lock release: %v %v", ok, err)
	}
}
