// Package auth implements JWT issuance/validation and RBAC authorization
// (auth.md). Identities carry user/tenant/roles; permission codes are resolved
// at request time by the Authorizer, never embedded in tokens.
package auth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/lease"
	"github.com/yekern/axon/support"
)

// Token types distinguish access from refresh so a refresh token (long TTL)
// can never be replayed as an access token.
const (
	accessType  = "access"
	refreshType = "refresh"
)

// refreshKeyPrefix namespaces refresh tokens by guard/user/family so RevokeAll
// can delete every family for a user and reuse detection can delete one family.
const refreshKeyPrefix = cache.KeyPrefixRefresh

// refreshLockKeyPrefix is inside KeyPrefixRefresh so cache.Clear preserves
// in-flight auth serialization locks along with refresh-token state.
const refreshLockKeyPrefix = refreshKeyPrefix + "lock:"

const (
	defaultRefreshLockTTL        = 10 * time.Second
	defaultRefreshLockWait       = 5 * time.Second
	defaultRefreshLockOpTimeout  = 5 * time.Second
	defaultRefreshCacheOpTimeout = 5 * time.Second
	refreshLockRetryPeriod       = 5 * time.Millisecond
)

// JWTManager signs and validates HS-family JWTs (algorithm whitelist) and
// manages refresh tokens in the shared cache (auth.md §3–4).
type JWTManager struct {
	guard      string // guard name, namespaces the refresh cache (multi-guard)
	key        []byte
	algo       string
	issuer     string
	audience   string
	ttl        time.Duration
	refreshTTL time.Duration
	cache      cache.CacheInterface

	refreshLockTTL        time.Duration
	refreshLockWait       time.Duration
	refreshLockOpTimeout  time.Duration
	refreshCacheOpTimeout time.Duration
}

// SetCache replaces the refresh-token/revocation cache backend. Bootstrap calls
// it during provider-time SetCache propagation, before requests are served.
func (m *JWTManager) SetCache(c cache.CacheInterface) {
	if m == nil {
		return
	}
	m.cache = c
}

// NewJWTManager builds a single guard's manager from its config and the shared
// cache. It validates the algorithm whitelist and the secret length, applying
// defaults for empty algo/TTL fields.
func NewJWTManager(guard string, cfg config.JWTGuardConfig, c cache.CacheInterface) (*JWTManager, error) {
	if len(cfg.Secret) < 32 {
		return nil, errors.New("auth: guard secret must be at least 32 bytes")
	}
	algo := cfg.Algo
	if algo == "" {
		algo = "HS256"
	}
	if !validAlgo(algo) {
		return nil, fmt.Errorf("auth: unsupported algo %q (want HS256/HS384/HS512)", algo)
	}
	issuer := cfg.Issuer
	if issuer == "" {
		issuer = "axon"
	}
	audience := cfg.Audience
	if audience == "" {
		audience = "axon-app"
	}
	ttlStr := cfg.TTL
	if ttlStr == "" {
		ttlStr = "2h"
	}
	ttl, err := time.ParseDuration(ttlStr)
	if err != nil || ttl <= 0 {
		return nil, fmt.Errorf("auth: invalid ttl %q", ttlStr)
	}
	refreshStr := cfg.RefreshTTL
	if refreshStr == "" {
		refreshStr = "720h"
	}
	refreshTTL, err := time.ParseDuration(refreshStr)
	if err != nil || refreshTTL <= 0 {
		return nil, fmt.Errorf("auth: invalid refresh_ttl %q", refreshStr)
	}
	if c == nil {
		return nil, errors.New("auth: cache is required for refresh tokens")
	}
	return &JWTManager{
		guard:      guard,
		key:        []byte(cfg.Secret),
		algo:       algo,
		issuer:     issuer,
		audience:   audience,
		ttl:        ttl,
		refreshTTL: refreshTTL,
		cache:      c,

		refreshLockTTL:        defaultRefreshLockTTL,
		refreshLockWait:       defaultRefreshLockWait,
		refreshLockOpTimeout:  defaultRefreshLockOpTimeout,
		refreshCacheOpTimeout: defaultRefreshCacheOpTimeout,
	}, nil
}

func validAlgo(a string) bool {
	return a == "HS256" || a == "HS384" || a == "HS512"
}

func (m *JWTManager) method() jwt.SigningMethod {
	switch m.algo {
	case "HS256":
		return jwt.SigningMethodHS256
	case "HS384":
		return jwt.SigningMethodHS384
	default:
		return jwt.SigningMethodHS512
	}
}

// claims is the JWT payload. sub/iss/aud/exp/iat/jti come from RegisteredClaims;
// tenant/roles are identity only (permission codes are NOT embedded).
type claims struct {
	TenantID string   `json:"tenant,omitempty"`
	Roles    []string `json:"roles,omitempty"`
	Type     string   `json:"typ"`
	Family   string   `json:"fam,omitempty"` // refresh token family (one login/device chain)
	jwt.RegisteredClaims
}

func (c claims) identity(guard string) *support.Identity {
	id := &support.Identity{UserID: c.Subject, TenantID: c.TenantID, Roles: c.Roles, Guard: guard}
	if c.ExpiresAt != nil {
		id.ExpiresAt = c.ExpiresAt.Time
	}
	return id
}

// Sign issues an access+refresh pair for the identity and stores the refresh
// token in a new refresh-token family (TTL = refresh_ttl). It shares the
// per-user serialization lock with Refresh/RevokeAll so a force logout and a
// concurrent refresh cannot leave a live refresh token behind.
func (m *JWTManager) Sign(identity *support.Identity) (access, refresh string, err error) {
	if identity == nil || identity.UserID == "" {
		return "", "", errors.New("auth: identity with a UserID is required")
	}
	err = m.withUserLock(identity.UserID, func(ctx context.Context) error {
		var serr error
		access, refresh, serr = m.issuePairLocked(ctx, identity, "")
		return serr
	})
	if err != nil {
		return "", "", err
	}
	return access, refresh, nil
}

// issuePairLocked issues a fresh access+refresh pair and records the refresh
// token under the given family. An empty family starts a new login family;
// Refresh passes the consumed token's family so rotation stays in that family.
// Callers must hold withUserLock for identity.UserID (except internal use).
func (m *JWTManager) issuePairLocked(ctx context.Context, identity *support.Identity, familyID string) (access, refresh string, err error) {
	if identity == nil || identity.UserID == "" {
		return "", "", errors.New("auth: identity with a UserID is required")
	}
	now := time.Now()
	access, err = m.signTokenWithJTI(identity, accessType, uuid.NewString(), "", now, m.ttl)
	if err != nil {
		return "", "", err
	}
	refreshJTI := uuid.NewString()
	if familyID == "" {
		familyID = uuid.NewString()
	}
	refresh, err = m.signTokenWithJTI(identity, refreshType, refreshJTI, familyID, now, m.refreshTTL)
	if err != nil {
		return "", "", err
	}
	setCtx, cancel := m.cacheContext(ctx)
	defer cancel()
	if err := m.cache.Set(setCtx, m.refreshKey(identity.UserID, familyID, refreshJTI), identity.TenantID, m.refreshTTL); err != nil {
		return "", "", fmt.Errorf("auth: store refresh: %w", err)
	}
	return access, refresh, nil
}

func (m *JWTManager) signTokenWithJTI(identity *support.Identity, typ, jti, family string, now time.Time, ttl time.Duration) (string, error) {
	c := claims{
		TenantID: identity.TenantID,
		Roles:    identity.Roles,
		Type:     typ,
		Family:   family,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    m.issuer,
			Subject:   identity.UserID,
			Audience:  jwt.ClaimStrings{m.audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			ID:        jti,
		},
	}
	tok := jwt.NewWithClaims(m.method(), c)
	return tok.SignedString(m.key)
}

// Parse validates an access token (signature, exp, iss, aud, type) and returns
// the identity. The signing method is fixed from config; the header's alg is
// never trusted (HS/RS confusion safe).
func (m *JWTManager) Parse(token string) (*support.Identity, error) {
	c, err := m.parse(token, accessType)
	if err != nil {
		return nil, err
	}
	return c.identity(m.guard), nil
}

func (m *JWTManager) parse(token string, typ string) (*claims, error) {
	c := &claims{}
	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{m.algo}),
		jwt.WithExpirationRequired(),
	}
	if m.issuer != "" {
		opts = append(opts, jwt.WithIssuer(m.issuer))
	}
	if m.audience != "" {
		opts = append(opts, jwt.WithAudience(m.audience))
	}
	_, err := jwt.ParseWithClaims(token, c, func(t *jwt.Token) (any, error) {
		if t.Method.Alg() != m.algo {
			return nil, fmt.Errorf("auth: unexpected signing method %q", t.Method.Alg())
		}
		return m.key, nil
	}, opts...)
	if err != nil {
		return nil, err
	}
	if c.Type != typ {
		return nil, fmt.Errorf("auth: token type %q, want %q", c.Type, typ)
	}
	return c, nil
}

// Refresh validates a refresh token and atomically consumes it (GetAndDelete),
// then rotates a fresh access+refresh pair in the same token family. Rotation
// makes the old refresh single-use; replaying a consumed/revoked token revokes
// the whole family (all generations of that login/device chain). Sign, Refresh
// and RevokeAll share a per-user serialization lock, so force logout racing
// with an in-flight refresh cannot leave a live refresh token behind
// (auth.md §4).
func (m *JWTManager) Refresh(refreshToken string) (access, newRefresh string, err error) {
	c, err := m.parse(refreshToken, refreshType)
	if err != nil {
		return "", "", err
	}
	family := c.Family
	err = m.withUserLock(c.Subject, func(ctx context.Context) error {
		if family == "" {
			// Backward compatibility for a refresh token minted before families:
			// consume the legacy key and start a new family for its successor.
			legacyKey := refreshKeyPrefix + m.guard + ":" + encodeComponent(c.Subject) + ":" + c.ID
			ok, cerr := m.consumeRefreshBounded(ctx, legacyKey)
			if cerr != nil {
				// Cache backend failure: do not mistake it for a revoked token.
				return cerr
			}
			if !ok {
				// A legacy familyless token has no family id to target. On a
				// true cache miss (already consumed/revoked/replayed), revoke
				// every refresh family for this guard/user so a rotated
				// successor cannot stay active.
				if derr := m.deletePrefixBounded(ctx, refreshKeyPrefix+m.guard+":"+encodeComponent(c.Subject)+":"); derr != nil {
					return fmt.Errorf("auth: refresh token reuse detected (family revoke failed: %w)", derr)
				}
				return errors.New("auth: refresh token reuse or revocation detected")
			}
			var serr error
			access, newRefresh, serr = m.issuePairLocked(ctx, c.identity(m.guard), "")
			return serr
		}
		ok, cerr := m.consumeRefreshBounded(ctx, m.refreshKey(c.Subject, family, c.ID))
		if cerr != nil {
			// Cache backend failure: do NOT treat it as a real miss and do not
			// revoke the family on a transient outage.
			return cerr
		}
		if !ok {
			// True cache miss: the token was already consumed/revoked, so this
			// is replay; revoke the whole family.
			if derr := m.deletePrefixBounded(ctx, m.refreshFamilyPrefix(c.Subject, family)); derr != nil {
				return fmt.Errorf("auth: refresh token reuse detected (family revoke failed: %w)", derr)
			}
			return errors.New("auth: refresh token reuse or revocation detected")
		}
		var serr error
		access, newRefresh, serr = m.issuePairLocked(ctx, c.identity(m.guard), family)
		return serr
	})
	if err != nil {
		return "", "", err
	}
	return access, newRefresh, nil
}

// consumeRefresh atomically consumes a refresh-token key. Built-in backends
// implement the error-aware read capability so a transport/backend failure is
// returned separately from a true miss; a true miss is what triggers reuse
// detection, while a backend failure must leave the family untouched.
func (m *JWTManager) consumeRefresh(ctx context.Context, key string) (bool, error) {
	res := cache.FetchAndDelete(ctx, m.cache, key)
	switch res.Status {
	case cache.ReadUnavailable:
		return false, fmt.Errorf("auth: refresh store unavailable: %w", res.Err)
	case cache.ReadHit:
		return true, nil
	default:
		// Miss and corrupt consumed records are both treated as reuse/replay.
		return false, nil
	}
}

// Revoke invalidates one login/device refresh chain (its token family). It
// shares the per-user lock with Sign/Refresh/RevokeAll so a concurrent rotation
// cannot leave a successor inside the revoked family alive.
func (m *JWTManager) Revoke(refreshToken string) error {
	c, err := m.parse(refreshToken, refreshType)
	if err != nil {
		return err
	}
	return m.withUserLock(c.Subject, func(ctx context.Context) error {
		if c.Family == "" {
			return m.deleteKeyBounded(ctx, refreshKeyPrefix+m.guard+":"+encodeComponent(c.Subject)+":"+c.ID)
		}
		return m.deletePrefixBounded(ctx, m.refreshFamilyPrefix(c.Subject, c.Family))
	})
}

// RevokeAll invalidates every refresh token family for a user in this guard
// (force logout). The guard name in the prefix keeps guards isolated. It shares
// the per-user serialization lock with Sign and Refresh.
func (m *JWTManager) RevokeAll(userID string) error {
	return m.withUserLock(userID, func(ctx context.Context) error {
		return m.deletePrefixBounded(ctx, refreshKeyPrefix+m.guard+":"+encodeComponent(userID)+":")
	})
}

// refreshLocalMu is the in-process fallback serialization used when the cache
// backend does not expose AtomicLockStore.
var refreshLocalMu sync.Mutex

// withUserLock serializes Sign, refresh rotation and force-revocation for one
// user. Built-in cache backends implement AtomicLockStore; the cross-instance
// lock uses the unified lease primitive so long critical sections renew their
// lease and observe ownership loss instead of relying on a fixed TTL.
func (m *JWTManager) withUserLock(userID string, fn func(context.Context) error) (fnErr error) {
	ls, ok := m.cache.(cache.AtomicLockStore)
	if !ok {
		refreshLocalMu.Lock()
		defer refreshLocalMu.Unlock()
		return fn(context.Background())
	}
	key := refreshLockKeyPrefix + m.guard + ":" + encodeComponent(userID)
	leaseTTL := positiveDuration(m.refreshLockTTL, defaultRefreshLockTTL)
	opTimeout := positiveDuration(m.refreshLockOpTimeout, defaultRefreshLockOpTimeout)
	l := lease.New(ls, key, leaseTTL, lease.WithOpTimeout(opTimeout))

	acquireCtx, cancelAcquire := context.WithTimeout(context.Background(), positiveDuration(m.refreshLockWait, defaultRefreshLockWait))
	defer cancelAcquire()
	for {
		acquired, err := l.Acquire(acquireCtx)
		if err != nil {
			if acquireCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return errors.New("auth: refresh lock timeout")
			}
			return fmt.Errorf("auth: refresh lock unavailable: %w", err)
		}
		if acquired {
			break
		}
		if acquireCtx.Err() != nil {
			return errors.New("auth: refresh lock timeout")
		}
		timer := time.NewTimer(refreshLockRetryPeriod)
		select {
		case <-acquireCtx.Done():
			timer.Stop()
			return errors.New("auth: refresh lock timeout")
		case <-timer.C:
		}
	}

	runCtx, cancelRun := context.WithCancel(context.Background())
	hb := l.StartHeartbeat(context.Background(), lease.HeartbeatHooks{
		OnLost: func(error) { cancelRun() },
	})
	defer func() {
		cancelRun()
		hb.Stop()
		if r := recover(); r != nil {
			// Release before propagating the panic so a callback/cache panic
			// cannot leak the heartbeat goroutine or hold the user lock until
			// its TTL expires.
			relCtx, relCancel := context.WithTimeout(context.Background(), opTimeout)
			_, _ = l.Release(relCtx)
			relCancel()
			panic(r)
		}
		if lostErr := hb.Err(); lostErr != nil || l.Lost() {
			if lostErr == nil {
				lostErr = lease.ErrLost
			}
			lostErr = fmt.Errorf("auth: refresh lock lost: %w", lostErr)
			if fnErr == nil {
				fnErr = lostErr
			} else if !errors.Is(fnErr, lease.ErrLost) {
				fnErr = errors.Join(lostErr, fnErr)
			}
			return
		}
		relCtx, relCancel := context.WithTimeout(context.Background(), opTimeout)
		released, relErr := l.Release(relCtx)
		relCancel()
		if relErr != nil {
			if fnErr == nil {
				fnErr = fmt.Errorf("auth: refresh lock release: %w", relErr)
			}
			return
		}
		if !released {
			lostErr := fmt.Errorf("auth: refresh lock lost: %w", lease.ErrLost)
			if fnErr == nil {
				fnErr = lostErr
			} else {
				fnErr = errors.Join(lostErr, fnErr)
			}
		}
	}()
	fnErr = fn(runCtx)
	return fnErr
}

func positiveDuration(v, fallback time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return fallback
}

func (m *JWTManager) cacheContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, positiveDuration(m.refreshCacheOpTimeout, defaultRefreshCacheOpTimeout))
}

func (m *JWTManager) consumeRefreshBounded(ctx context.Context, key string) (bool, error) {
	opCtx, cancel := m.cacheContext(ctx)
	defer cancel()
	return m.consumeRefresh(opCtx, key)
}

func (m *JWTManager) deletePrefixBounded(ctx context.Context, prefix string) error {
	opCtx, cancel := m.cacheContext(ctx)
	defer cancel()
	return m.cache.DeleteByPrefix(opCtx, prefix)
}

func (m *JWTManager) deleteKeyBounded(ctx context.Context, key string) error {
	opCtx, cancel := m.cacheContext(ctx)
	defer cancel()
	return m.cache.Delete(opCtx, key)
}

// refreshFamilyPrefix namespaces one refresh-token family by guard + user +
// family. The user and family IDs are encoded so they cannot collide with
// another user's or family's prefix.
func (m *JWTManager) refreshFamilyPrefix(userID, familyID string) string {
	return refreshKeyPrefix + m.guard + ":" + encodeComponent(userID) + ":" + encodeComponent(familyID) + ":"
}

// refreshKey namespaces an active refresh token by guard + user + family + jti.
func (m *JWTManager) refreshKey(userID, familyID, jti string) string {
	return m.refreshFamilyPrefix(userID, familyID) + jti
}
