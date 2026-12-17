package auth_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/support"
)

func TestAuthorizerCheckContextProviderFailureAndPanic(t *testing.T) {
	id := &support.Identity{UserID: "u1"}
	baseErr := errors.New("permission db down")
	providerErr := auth.NewRBACAuthorizer(nil, func(context.Context, *support.Identity) ([]string, error) {
		return nil, baseErr
	}, 0, time.Minute)
	ok, err := providerErr.CheckContext(context.Background(), id, []string{"a:read"})
	if ok || !errors.Is(err, auth.ErrAuthorizerUnavailable) || !errors.Is(err, baseErr) {
		t.Fatalf("provider error CheckContext = %v, %v; want false + ErrAuthorizerUnavailable + base error", ok, err)
	}
	if providerErr.Check(id, []string{"a:read"}) {
		t.Fatal("legacy Check allowed on provider error")
	}

	panicAuthorizer := auth.NewRBACAuthorizer(nil, func(context.Context, *support.Identity) ([]string, error) {
		panic("provider exploded")
	}, 0, time.Minute)
	ok, err = panicAuthorizer.CheckContext(context.Background(), id, []string{"a:read"})
	if ok || !errors.Is(err, auth.ErrAuthorizerUnavailable) || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("provider panic CheckContext = %v, %v; want false + unavailable panic", ok, err)
	}
	if panicAuthorizer.Check(id, []string{"a:read"}) {
		t.Fatal("legacy Check allowed after provider panic")
	}

	// Nil identity and nil provider stay plain denials (not unavailable).
	if ok, err := providerErr.CheckContext(context.Background(), nil, []string{"a:read"}); ok || err != nil {
		t.Fatalf("nil identity = %v, %v; want false,nil", ok, err)
	}
	nilProvider := auth.NewRBACAuthorizer(nil, nil, 0, time.Minute)
	if ok, err := nilProvider.CheckContext(context.Background(), id, []string{"a:read"}); ok || err != nil {
		t.Fatalf("nil provider = %v, %v; want false,nil", ok, err)
	}
}

func TestAuthorizerProviderTimeoutAndCancellation(t *testing.T) {
	id := &support.Identity{UserID: "u1"}
	release := make(chan struct{})
	blocking := func(context.Context, *support.Identity) ([]string, error) {
		<-release // deliberately ignores ctx to test the hard timeout boundary
		return []string{"a:read"}, nil
	}
	a := auth.NewRBACAuthorizer(nil, blocking, 0, time.Minute)
	a.SetProviderTimeout(30 * time.Millisecond)
	if got := a.ProviderTimeout(); got != 30*time.Millisecond {
		t.Fatalf("ProviderTimeout = %s, want 30ms", got)
	}
	start := time.Now()
	ok, err := a.CheckContext(context.Background(), id, []string{"a:read"})
	elapsed := time.Since(start)
	if ok || !errors.Is(err, auth.ErrAuthorizerUnavailable) {
		t.Fatalf("blocking provider = %v, %v; want false + ErrAuthorizerUnavailable", ok, err)
	}
	if elapsed > time.Second {
		t.Fatalf("blocking provider check took %s, want bounded", elapsed)
	}

	// Caller context cancellation shortens the provider boundary and is
	// observable through errors.Is without allowing access.
	a.SetProviderTimeout(time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start = time.Now()
	ok, err = a.CheckContext(ctx, id, []string{"a:read"})
	if ok || !errors.Is(err, auth.ErrAuthorizerUnavailable) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled provider = %v, %v; want false + unavailable + context.Canceled", ok, err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("cancelled provider check took %s, want bounded", elapsed)
	}
	close(release)
}

func TestAuthorizerCacheFailureFallbackAndProviderError(t *testing.T) {
	fc := &failingAuthCache{CacheInterface: newCache(t)}
	fc.failReads.Store(true)
	id := &support.Identity{UserID: "u1"}
	a := auth.NewRBACAuthorizer(fc, func(context.Context, *support.Identity) ([]string, error) {
		return []string{"user:read"}, nil
	}, 0, time.Minute)
	if ok, err := a.CheckContext(context.Background(), id, []string{"user:read"}); err != nil || !ok {
		t.Fatalf("cache failure fallback = %v, %v; want true,nil", ok, err)
	}

	providerErr := errors.New("provider down")
	b := auth.NewRBACAuthorizer(fc, func(context.Context, *support.Identity) ([]string, error) {
		return nil, providerErr
	}, 0, time.Minute)
	if ok, err := b.CheckContext(context.Background(), id, []string{"user:read"}); ok || !errors.Is(err, auth.ErrAuthorizerUnavailable) || !errors.Is(err, providerErr) {
		t.Fatalf("cache failure + provider error = %v, %v; want unavailable", ok, err)
	}
}

func TestAuthorizerVersionBumpAndInvalidateAll(t *testing.T) {
	var calls atomic.Int32
	a := auth.NewRBACAuthorizer(newCache(t), func(context.Context, *support.Identity) ([]string, error) {
		calls.Add(1)
		return []string{"user:read"}, nil
	}, 0, time.Minute)
	id := &support.Identity{UserID: "u1"}
	if ok, err := a.CheckContext(context.Background(), id, []string{"user:read"}); err != nil || !ok {
		t.Fatalf("initial CheckContext = %v, %v", ok, err)
	}
	if ok, err := a.CheckContext(context.Background(), id, []string{"user:read"}); err != nil || !ok {
		t.Fatalf("cached CheckContext = %v, %v", ok, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("provider calls before bump = %d, want 1", calls.Load())
	}
	if got := a.BumpVersion(); got != 1 || a.Version() != 1 {
		t.Fatalf("BumpVersion = %d Version = %d, want 1/1", got, a.Version())
	}
	if ok, err := a.CheckContext(context.Background(), id, []string{"user:read"}); err != nil || !ok {
		t.Fatalf("post-bump CheckContext = %v, %v", ok, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("provider calls after bump = %d, want 2", calls.Load())
	}
	if err := a.InvalidateAll(); err != nil {
		t.Fatalf("InvalidateAll: %v", err)
	}
	if a.Version() != 2 {
		t.Fatalf("Version after InvalidateAll = %d, want 2", a.Version())
	}
	if _, err := a.CheckContext(context.Background(), id, []string{"user:read"}); err != nil {
		t.Fatalf("post-InvalidateAll CheckContext: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("provider calls after InvalidateAll = %d, want 3", calls.Load())
	}

	// InvalidateAll propagates cache deletion errors while still bumping.
	fc := &failingAuthCache{CacheInterface: newCache(t)}
	fc.failDelete.Store(true)
	b := auth.NewRBACAuthorizer(fc, func(context.Context, *support.Identity) ([]string, error) {
		return []string{"user:read"}, nil
	}, 0, time.Minute)
	if err := b.InvalidateAll(); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("InvalidateAll cache error = %v, want delete error", err)
	}
	if b.Version() != 1 {
		t.Fatalf("Version after failed InvalidateAll = %d, want 1", b.Version())
	}
}
