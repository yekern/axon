package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/support"
)

const (
	defaultProviderTimeout = 2 * time.Second
	// maxConcurrentProviderCalls bounds provider goroutines per authorizer so a
	// provider that ignores ctx cannot accumulate unbounded leaked goroutines.
	maxConcurrentProviderCalls = 32
)

// ErrAuthorizerUnavailable marks permission-check failures where the provider
// or cache could not produce an authoritative decision (timeout, cancellation,
// provider error or panic). Middleware maps it to HTTP 503 instead of 403.
var ErrAuthorizerUnavailable = errors.New("auth: permission check unavailable")

// Authorizer decides whether an identity satisfies a set of permission codes.
type Authorizer interface {
	// Check returns true when the identity satisfies every required code
	// (all-of). A code containing "|" is any-of within that single code. A nil
	// identity always returns false.
	Check(id *support.Identity, required []string) bool
}

// ContextAuthorizer is the additive context-aware capability. Check stays the
// compatibility wrapper; consumers that need deterministic timeout/cancellation
// and availability errors type-assert to this interface (or use
// auth.CheckContext).
type ContextAuthorizer interface {
	Authorizer
	// CheckContext evaluates all-of/any-of permission codes under ctx. A
	// provider/cache failure is reported as ErrAuthorizerUnavailable rather
	// than being collapsed into a permission denial.
	CheckContext(ctx context.Context, id *support.Identity, required []string) (bool, error)
}

// CheckContext invokes the context-aware authorizer when available, falling
// back to legacy Check for custom Authorizer implementations.
func CheckContext(ctx context.Context, authorizer Authorizer, id *support.Identity, required []string) (bool, error) {
	if id == nil || isNilValue(authorizer) {
		return false, nil
	}
	if ca, ok := authorizer.(ContextAuthorizer); ok {
		return ca.CheckContext(ctx, id, required)
	}
	return authorizer.Check(id, required), nil
}

// PermissionProvider resolves an identity's permission codes (roles →
// permissions are the project's responsibility, e.g. a DB lookup). Returning
// the wildcard "*" marks a super administrator.
type PermissionProvider func(ctx context.Context, id *support.Identity) ([]string, error)

// RBACAuthorizer resolves permissions via the provider, caches them by
// (tenant, version, user), and evaluates all-of/any-of with a super-admin
// short-circuit (auth.md §5).
type RBACAuthorizer struct {
	mu              sync.RWMutex
	cache           cache.CacheInterface
	provider        PermissionProvider
	version         int64
	ttl             time.Duration
	providerTimeout time.Duration
	providerSlots   chan struct{}
}

// NewRBACAuthorizer builds the authorizer. cache may be nil (no caching);
// provider must not be nil.
func NewRBACAuthorizer(c cache.CacheInterface, provider PermissionProvider, version int, ttl time.Duration) *RBACAuthorizer {
	return &RBACAuthorizer{
		cache:           c,
		provider:        provider,
		version:         int64(version),
		ttl:             ttl,
		providerTimeout: defaultProviderTimeout,
		providerSlots:   make(chan struct{}, maxConcurrentProviderCalls),
	}
}

// SetCache replaces the permission cache backend.
func (a *RBACAuthorizer) SetCache(c cache.CacheInterface) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.cache = c
	a.mu.Unlock()
}

// SetProviderTimeout bounds each permission-provider call. Non-positive values
// restore the default (2s); the caller context can impose a shorter deadline
// or cancel the call at any time.
func (a *RBACAuthorizer) SetProviderTimeout(d time.Duration) {
	if a == nil {
		return
	}
	if d <= 0 {
		d = defaultProviderTimeout
	}
	a.mu.Lock()
	a.providerTimeout = d
	a.mu.Unlock()
}

// ProviderTimeout returns the configured provider timeout.
func (a *RBACAuthorizer) ProviderTimeout() time.Duration {
	if a == nil {
		return defaultProviderTimeout
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.providerTimeout <= 0 {
		return defaultProviderTimeout
	}
	return a.providerTimeout
}

// Version returns the current permission-cache version.
func (a *RBACAuthorizer) Version() int {
	if a == nil {
		return 0
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return int(a.version)
}

// BumpVersion increments the cache version. Check calls after the bump use a
// new key namespace (coarse-grained invalidation for this instance).
func (a *RBACAuthorizer) BumpVersion() int {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	a.version++
	v := int(a.version)
	a.mu.Unlock()
	return v
}

// InvalidateAll bumps the permission-cache version and removes all permission
// cache entries (across tenants/guards/versions). A cache delete failure is
// returned to the caller; the version was still bumped.
func (a *RBACAuthorizer) InvalidateAll() error {
	if a == nil {
		return nil
	}
	a.BumpVersion()
	a.mu.RLock()
	c := a.cache
	a.mu.RUnlock()
	if c == nil {
		return nil
	}
	return c.DeleteByPrefix(context.Background(), cache.KeyPrefixPermission)
}

// Check evaluates required (all-of, with "|" any-of inside a code). It keeps
// the legacy signature and is the compatibility wrapper around CheckContext;
// provider failures/timeouts/panics deny safely.
func (a *RBACAuthorizer) Check(id *support.Identity, required []string) bool {
	ok, _ := a.CheckContext(context.Background(), id, required)
	return ok
}

// CheckContext evaluates required under ctx, distinguishing denial from
// provider/cache unavailability. Cache read errors fall back to the provider;
// provider errors, timeouts, cancellation and panics return
// ErrAuthorizerUnavailable with a false decision (fail-closed).
func (a *RBACAuthorizer) CheckContext(ctx context.Context, id *support.Identity, required []string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if id == nil {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("%w: %w", ErrAuthorizerUnavailable, err)
	}
	if a == nil {
		return false, nil
	}
	a.mu.RLock()
	c := a.cache
	provider := a.provider
	version := a.version
	ttl := a.ttl
	timeout := a.providerTimeout
	slots := a.providerSlots
	a.mu.RUnlock()
	if provider == nil {
		return false, nil
	}
	key := permKey(id.TenantID, id.Guard, int(version), id.UserID)
	if c != nil {
		// Cache miss, corrupt payload and unavailable reads all fall back to
		// the provider; the provider result remains authoritative.
		if res := cache.Fetch(ctx, c, key); res.Status == cache.ReadHit {
			if perms, ok := res.Value.([]string); ok {
				return evaluatePermissions(perms, required), nil
			}
		}
	}
	perms, err := callPermissionProvider(ctx, provider, id, timeout, slots)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrAuthorizerUnavailable, err)
	}
	if c != nil {
		_ = c.Set(ctx, key, perms, ttl)
	}
	return evaluatePermissions(perms, required), nil
}

type providerResult struct {
	perms []string
	err   error
}

func callPermissionProvider(ctx context.Context, provider PermissionProvider, id *support.Identity, timeout time.Duration, slots chan struct{}) ([]string, error) {
	if timeout <= 0 {
		timeout = defaultProviderTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := callCtx.Err(); err != nil {
		return nil, err
	}
	// Acquire a bounded concurrency slot before spawning the provider
	// goroutine. A provider that ignores ctx can pin at most
	// maxConcurrentProviderCalls goroutines; further calls fail closed once
	// their provider timeout expires instead of accumulating goroutines.
	select {
	case slots <- struct{}{}:
	case <-callCtx.Done():
		return nil, callCtx.Err()
	}
	results := make(chan providerResult, 1)
	go func() {
		var res providerResult
		func() {
			defer func() {
				if r := recover(); r != nil {
					res = providerResult{err: fmt.Errorf("permission provider panic: %v", r)}
				}
			}()
			res.perms, res.err = provider(callCtx, id)
		}()
		<-slots
		results <- res
	}()
	select {
	case <-callCtx.Done():
		return nil, callCtx.Err()
	case res := <-results:
		if res.err != nil {
			return nil, res.err
		}
		return res.perms, nil
	}
}

func evaluatePermissions(perms []string, required []string) bool {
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

// InvalidateUser removes the cached permissions for a user (role/permission
// change), so the next Check re-resolves via the provider (auth.md §5). A
// version bump invalidates all users at once (coarse-grained).
func (a *RBACAuthorizer) InvalidateUser(tenantID, userID string) error {
	if a == nil {
		return nil
	}
	a.mu.RLock()
	c := a.cache
	version := a.version
	a.mu.RUnlock()
	if c == nil {
		return nil
	}
	// Key layout puts the encoded user last-prefix before the guard, so a
	// prefix delete invalidates every guard's cached permissions for the user.
	prefix := fmt.Sprintf(cache.KeyPrefixPermission+"%s:v%d:%s:", encodeComponent(tenantID), version, encodeComponent(userID))
	return c.DeleteByPrefix(context.Background(), prefix)
}

func permKey(tenantID, guard string, version int, userID string) string {
	// Encode components so a crafted tenant/user/guard ID cannot collide two
	// identities' cached permission entries. The guard namespaces independent
	// account systems so two guards with the same numeric user ID never share
	// cached permissions.
	return fmt.Sprintf(cache.KeyPrefixPermission+"%s:v%d:%s:%s", encodeComponent(tenantID), version, encodeComponent(userID), encodeComponent(guard))
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
