package auth

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/support"
)

type legacyRefreshFaultCache struct {
	*refreshProbeCache
	failReads   atomic.Bool
	failDeletes atomic.Bool
}

func (c *legacyRefreshFaultCache) GetWithError(ctx context.Context, key string) (any, bool, error) {
	if c.failReads.Load() {
		return nil, false, errors.New("legacy cache unavailable")
	}
	return cache.GetChecked(ctx, c.refreshProbeCache.CacheInterface, key)
}

func (c *legacyRefreshFaultCache) GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error) {
	if c.failReads.Load() {
		return nil, false, errors.New("legacy cache unavailable")
	}
	return cache.GetAndDeleteChecked(ctx, c.refreshProbeCache.CacheInterface, key)
}

func (c *legacyRefreshFaultCache) HasWithError(ctx context.Context, key string) (bool, error) {
	if c.failReads.Load() {
		return false, errors.New("legacy cache unavailable")
	}
	return cache.HasChecked(ctx, c.refreshProbeCache.CacheInterface, key)
}

func (c *legacyRefreshFaultCache) DeleteByPrefix(ctx context.Context, prefix string) error {
	if c.failDeletes.Load() {
		return errors.New("legacy cache delete unavailable")
	}
	return c.refreshProbeCache.CacheInterface.DeleteByPrefix(ctx, prefix)
}

func seedLegacyRefresh(t *testing.T, m *JWTManager, c cache.CacheInterface, id *support.Identity) (token, key string) {
	t.Helper()
	jti := uuid.NewString()
	token, err := m.signTokenWithJTI(id, refreshType, jti, "", time.Now(), m.refreshTTL)
	if err != nil {
		t.Fatalf("sign legacy refresh token: %v", err)
	}
	key = refreshKeyPrefix + m.guard + ":" + encodeComponent(id.UserID) + ":" + jti
	if err := c.Set(context.Background(), key, id.TenantID, m.refreshTTL); err != nil {
		t.Fatalf("store legacy refresh key: %v", err)
	}
	return token, key
}

func TestLegacyRefreshReplayRevokesUserFamilies(t *testing.T) {
	probe := newRefreshProbeCache(t)
	m := newInternalJWT(t, probe, nil)
	legacy, _ := seedLegacyRefresh(t, m, probe, &support.Identity{UserID: "u1", TenantID: "t1"})

	otherGuard, err := NewJWTManager("other", config.JWTGuardConfig{
		Secret:     "fedcba9876543210fedcba9876543210",
		Algo:       "HS256",
		Issuer:     "axon-other",
		Audience:   "app",
		TTL:        "2h",
		RefreshTTL: "720h",
	}, probe)
	if err != nil {
		t.Fatalf("other guard: %v", err)
	}
	_, otherGuardRefresh, err := otherGuard.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatalf("other guard Sign: %v", err)
	}
	_, otherUserRefresh, err := m.Sign(&support.Identity{UserID: "u2"})
	if err != nil {
		t.Fatalf("other user Sign: %v", err)
	}

	// A familyless legacy token is still accepted once and upgraded to a
	// modern family.
	_, successor, err := m.Refresh(legacy)
	if err != nil {
		t.Fatalf("first legacy Refresh: %v", err)
	}
	parsed, err := m.parse(successor, refreshType)
	if err != nil || parsed.Family == "" {
		t.Fatalf("successor family = %q, err=%v; want non-empty family", parsed.Family, err)
	}

	// A separate modern login family for the same user in the same guard.
	_, sameUserOtherFamily, err := m.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatalf("same-user family Sign: %v", err)
	}

	// Replaying the consumed legacy token must revoke every refresh family for
	// that guard/user, including the rotated successor and other login families.
	if _, _, err := m.Refresh(legacy); err == nil || !strings.Contains(err.Error(), "reuse") {
		t.Fatalf("legacy replay error = %v, want reuse detection", err)
	}
	if _, _, err := m.Refresh(successor); err == nil {
		t.Fatal("legacy replay left rotated successor active")
	}
	if _, _, err := m.Refresh(sameUserOtherFamily); err == nil {
		t.Fatal("legacy replay left another same-user family active")
	}

	// Other users and guards are isolated from the legacy replay revocation.
	if _, _, err := m.Refresh(otherUserRefresh); err != nil {
		t.Fatalf("other user family was revoked by legacy replay: %v", err)
	}
	if _, _, err := otherGuard.Refresh(otherGuardRefresh); err != nil {
		t.Fatalf("other guard family was revoked by legacy replay: %v", err)
	}
}

func TestLegacyRefreshCacheErrorDoesNotRevokeSuccessor(t *testing.T) {
	probe := newRefreshProbeCache(t)
	fault := &legacyRefreshFaultCache{refreshProbeCache: probe}
	m := newInternalJWT(t, fault, nil)
	legacy, _ := seedLegacyRefresh(t, m, fault, &support.Identity{UserID: "u1"})

	_, successor, err := m.Refresh(legacy)
	if err != nil {
		t.Fatalf("first legacy Refresh: %v", err)
	}

	fault.failReads.Store(true)
	if _, _, err := m.Refresh(legacy); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("legacy Refresh during cache outage = %v, want unavailable error", err)
	}

	// A transient read failure must not be treated as legacy replay and must
	// not revoke the successor family.
	fault.failReads.Store(false)
	if _, _, err := m.Refresh(successor); err != nil {
		t.Fatalf("successor was revoked by legacy cache outage: %v", err)
	}
}
