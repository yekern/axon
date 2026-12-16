package auth

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/support"
)

// Authorizer decides whether an identity satisfies a set of permission codes.
type Authorizer interface {
	// Check returns true when the identity satisfies every required code
	// (all-of). A code containing "|" is any-of within that single code. A nil
	// identity always returns false.
	Check(id *support.Identity, required []string) bool
}

// PermissionProvider resolves an identity's permission codes (roles →
// permissions are the project's responsibility, e.g. a DB lookup). Returning
// the wildcard "*" marks a super administrator.
type PermissionProvider func(ctx context.Context, id *support.Identity) ([]string, error)

// RBACAuthorizer resolves permissions via the provider, caches them by
// (tenant, version, user), and evaluates all-of/any-of with a super-admin
// short-circuit (auth.md §5).
type RBACAuthorizer struct {
	cache    cache.CacheInterface
	provider PermissionProvider
	version  int           // bumped to invalidate cached permissions
	ttl      time.Duration // permission cache TTL
}

// NewRBACAuthorizer builds the authorizer. cache may be nil (no caching);
// provider must not be nil.
func NewRBACAuthorizer(c cache.CacheInterface, provider PermissionProvider, version int, ttl time.Duration) *RBACAuthorizer {
	return &RBACAuthorizer{cache: c, provider: provider, version: version, ttl: ttl}
}

// Check evaluates required (all-of, with "|" any-of inside a code).
func (a *RBACAuthorizer) Check(id *support.Identity, required []string) bool {
	if id == nil || a.provider == nil {
		return false
	}
	perms := a.permissions(id)
	if perms == nil {
		return false
	}
	if contains(perms, "*") {
		return true // super administrator
	}
	for _, req := range required {
		alts := strings.Split(req, "|")
		matched := false
		for _, alt := range alts {
			if contains(perms, alt) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// permissions returns the cached (or freshly resolved) permission codes. A
// lookup failure yields nil (deny).
// InvalidateUser removes the cached permissions for a user (role/permission
// change), so the next Check re-resolves via the provider (auth.md §5). A
// version bump invalidates all users at once (coarse-grained).
func (a *RBACAuthorizer) InvalidateUser(tenantID, userID string) {
	if a.cache == nil {
		return
	}
	_ = a.cache.Delete(context.Background(), permKey(tenantID, a.version, userID))
}

func permKey(tenantID string, version int, userID string) string {
	// Encode components so a crafted tenant/user ID cannot collide two
	// identities' cached permission entries (e.g. tenant "a:v1:" vs "a").
	return fmt.Sprintf("perm:%s:v%d:%s", encodeComponent(tenantID), version, encodeComponent(userID))
}

func (a *RBACAuthorizer) permissions(id *support.Identity) []string {
	key := permKey(id.TenantID, a.version, id.UserID)
	ctx := context.Background()
	if a.cache != nil {
		if v, ok := a.cache.Get(ctx, key); ok {
			if perms, ok := v.([]string); ok {
				return perms
			}
		}
	}
	perms, err := a.provider(ctx, id)
	if err != nil {
		return nil
	}
	if a.cache != nil {
		_ = a.cache.Set(ctx, key, perms, a.ttl)
	}
	return perms
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
