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
	"github.com/yekern/axon/support"
)

// Token types distinguish access from refresh so a refresh token (long TTL)
// can never be replayed as an access token.
const (
	accessType  = "access"
	refreshType = "refresh"
)

// refreshKeyPrefix namespaces refresh tokens by user so RevokeAll can delete
// them with a single prefix delete.
const refreshKeyPrefix = "axon:refresh:"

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
	jwt.RegisteredClaims
}

func (c claims) identity(guard string) *support.Identity {
	return &support.Identity{UserID: c.Subject, TenantID: c.TenantID, Roles: c.Roles, Guard: guard}
}

// Sign issues an access+refresh pair for the identity and stores the refresh
// token in the cache (TTL = refresh_ttl).
func (m *JWTManager) Sign(identity *support.Identity) (access, refresh string, err error) {
	if identity == nil || identity.UserID == "" {
		return "", "", errors.New("auth: identity with a UserID is required")
	}
	now := time.Now()
	access, err = m.signToken(identity, accessType, now, m.ttl)
	if err != nil {
		return "", "", err
	}
	refreshJTI := uuid.NewString()
	refresh, err = m.signTokenWithJTI(identity, refreshType, refreshJTI, now, m.refreshTTL)
	if err != nil {
		return "", "", err
	}
	if err := m.cache.Set(context.Background(), m.refreshKey(identity.UserID, refreshJTI), identity.TenantID, m.refreshTTL); err != nil {
		return "", "", fmt.Errorf("auth: store refresh: %w", err)
	}
	return access, refresh, nil
}

func (m *JWTManager) signToken(identity *support.Identity, typ string, now time.Time, ttl time.Duration) (string, error) {
	return m.signTokenWithJTI(identity, typ, uuid.NewString(), now, ttl)
}

func (m *JWTManager) signTokenWithJTI(identity *support.Identity, typ, jti string, now time.Time, ttl time.Duration) (string, error) {
	c := claims{
		TenantID: identity.TenantID,
		Roles:    identity.Roles,
		Type:     typ,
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
// then rotates a fresh access+refresh pair. Rotation makes the old refresh
// single-use and is serialized with RevokeAll for the same user, so a force
// logout racing with an in-flight refresh cannot leave a live refresh token
// behind (auth.md §4).
func (m *JWTManager) Refresh(refreshToken string) (access, newRefresh string, err error) {
	c, err := m.parse(refreshToken, refreshType)
	if err != nil {
		return "", "", err
	}
	err = m.withUserLock(c.Subject, func() error {
		if _, ok := m.cache.GetAndDelete(context.Background(), m.refreshKey(c.Subject, c.ID)); !ok {
			return errors.New("auth: refresh token revoked or expired")
		}
		var serr error
		access, newRefresh, serr = m.Sign(c.identity(m.guard))
		return serr
	})
	if err != nil {
		return "", "", err
	}
	return access, newRefresh, nil
}

// Revoke invalidates a single refresh token (logout of one device).
func (m *JWTManager) Revoke(refreshToken string) error {
	c, err := m.parse(refreshToken, refreshType)
	if err != nil {
		return err
	}
	return m.cache.Delete(context.Background(), m.refreshKey(c.Subject, c.ID))
}

// RevokeAll invalidates every refresh token for a user in this guard (force
// logout). The guard name in the prefix keeps guards isolated. It shares the
// per-user serialization lock with Refresh.
func (m *JWTManager) RevokeAll(userID string) error {
	return m.withUserLock(userID, func() error {
		return m.cache.DeleteByPrefix(context.Background(), refreshKeyPrefix+m.guard+":"+encodeComponent(userID)+":")
	})
}

// refreshLocalMu is the in-process fallback serialization used when the cache
// backend does not expose AtomicLockStore.
var refreshLocalMu sync.Mutex

// withUserLock serializes refresh rotation and force-revocation for one user.
// Built-in cache backends implement AtomicLockStore, extending the exclusion
// across app instances.
func (m *JWTManager) withUserLock(userID string, fn func() error) error {
	ls, ok := m.cache.(cache.AtomicLockStore)
	if !ok {
		refreshLocalMu.Lock()
		defer refreshLocalMu.Unlock()
		return fn()
	}
	key := "axon:refresh-lock:" + m.guard + ":" + encodeComponent(userID)
	token := uuid.NewString()
	ctx := context.Background()
	deadline := time.Now().Add(5 * time.Second)
	for {
		acquired, err := ls.SetNX(ctx, key, token, 10*time.Second)
		if err != nil {
			return fmt.Errorf("auth: refresh lock: %w", err)
		}
		if acquired {
			defer func() { _, _ = ls.CompareAndDelete(context.WithoutCancel(ctx), key, token) }()
			return fn()
		}
		if time.Now().After(deadline) {
			return errors.New("auth: refresh lock timeout")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// refreshKey namespaces the refresh cache entry by guard + user + jti. The
// user ID is encoded so it cannot collide with another user's prefix (a ':'
// in the ID would otherwise let RevokeAll("a") also match user "a:b").
func (m *JWTManager) refreshKey(userID, jti string) string {
	return refreshKeyPrefix + m.guard + ":" + encodeComponent(userID) + ":" + jti
}
