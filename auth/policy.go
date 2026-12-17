package auth

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"unicode"

	"github.com/yekern/axon/support"
)

// Policy performs resource-level authorization ("can this identity perform
// action on this resource instance") on top of RBAC permission codes.
type Policy interface {
	Authorize(id *support.Identity, action string, resource any) bool
}

// PolicyRegistry is an isolated policy namespace. Package-level RegisterPolicy/
// Can/CanContext operate on the process-wide default registry for backwards
// compatibility; an Application uses its own scoped registry (with fallback
// lookup into the default registry so init()-registered generated policies keep
// working) to avoid cross-Application policy bleed.
type PolicyRegistry struct {
	mu       sync.RWMutex
	policies map[string]Policy
	fallback *PolicyRegistry
}

var defaultPolicyRegistry = NewPolicyRegistry()

// NewPolicyRegistry builds an empty independent policy registry.
func NewPolicyRegistry() *PolicyRegistry {
	return &PolicyRegistry{policies: map[string]Policy{}}
}

// NewScopedPolicyRegistry builds a registry with its own override map and
// fallback lookup into the process-wide default registry.
func NewScopedPolicyRegistry() *PolicyRegistry {
	r := NewPolicyRegistry()
	r.fallback = defaultPolicyRegistry
	return r
}

// DefaultPolicyRegistry returns the process-wide compatibility registry used
// by package-level RegisterPolicy/Can/CanContext.
func DefaultPolicyRegistry() *PolicyRegistry { return defaultPolicyRegistry }

// Register registers p for resource in r. Resource names are canonicalized by
// lowercasing and dropping separators, so "UserProfile", "user_profile",
// "user-profile" and "userprofile" all address the same policy key.
// Registering an existing canonical key replaces it; passing nil removes it.
func (r *PolicyRegistry) Register(resource string, p Policy) {
	if r == nil {
		r = defaultPolicyRegistry
	}
	key := normalizeResource(resource)
	if key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if isNilValue(p) {
		delete(r.policies, key)
		return
	}
	r.policies[key] = p
}

// Names returns the canonical policy keys registered directly in r.
func (r *PolicyRegistry) Names() []string {
	if r == nil {
		r = defaultPolicyRegistry
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.policies))
	for key := range r.policies {
		out = append(out, key)
	}
	return out
}

// RegisterPolicy is the compatibility wrapper over DefaultPolicyRegistry.
func RegisterPolicy(resource string, p Policy) { defaultPolicyRegistry.Register(resource, p) }

// Can authorizes action on a resource instance for id using the default
// registry. Errors are collapsed to false; use CanContext to observe them.
func Can(id *support.Identity, authorizer Authorizer, action string, resource any) bool {
	return defaultPolicyRegistry.Can(id, authorizer, action, resource)
}

// CanContext is the context-aware compatibility wrapper over the default
// registry.
func CanContext(ctx context.Context, id *support.Identity, authorizer Authorizer, action string, resource any) (bool, error) {
	return defaultPolicyRegistry.CanContext(ctx, id, authorizer, action, resource)
}

// Can authorizes action on resource using r.
func (r *PolicyRegistry) Can(id *support.Identity, authorizer Authorizer, action string, resource any) bool {
	ok, _ := r.CanContext(context.Background(), id, authorizer, action, resource)
	return ok
}

// CanContext authorizes action on resource using r. A matching Policy decides
// without consulting RBAC; otherwise authorization falls back to the RBAC
// authorizer via CheckContext (or legacy Check for custom authorizers).
func (r *PolicyRegistry) CanContext(ctx context.Context, id *support.Identity, authorizer Authorizer, action string, resource any) (bool, error) {
	if id == nil {
		return false, nil
	}
	if p, ok := r.PolicyFor(resource); ok {
		return p.Authorize(id, action, resource), nil
	}
	if isNilValue(authorizer) {
		return false, nil
	}
	return CheckContext(ctx, authorizer, id, []string{action})
}

// PolicyFor resolves the policy for resource, checking r first and then its
// optional fallback registry.
func (r *PolicyRegistry) PolicyFor(resource any) (Policy, bool) {
	if r == nil {
		r = defaultPolicyRegistry
	}
	if isNilValue(resource) {
		return nil, false
	}
	t := reflect.TypeOf(resource)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Name() == "" {
		return nil, false
	}
	name := t.Name()
	// Instantiations of generic types have Name() like "Box[int]"; policies are
	// registered by the base type name.
	if i := strings.IndexByte(name, '['); i >= 0 {
		name = name[:i]
	}
	key := normalizeResource(name)
	r.mu.RLock()
	p, ok := r.policies[key]
	r.mu.RUnlock()
	if ok {
		return p, true
	}
	if r.fallback != nil {
		return r.fallback.PolicyFor(resource)
	}
	return nil, false
}

// policyFor is kept for internal/package compatibility and resolves through the
// default registry.
func policyFor(resource any) (Policy, bool) {
	return defaultPolicyRegistry.PolicyFor(resource)
}

// isNilValue reports whether v is nil, including a typed nil pointer/interface
// stored in an interface value (e.g. var p *PostPolicy; RegisterPolicy("post", p)).
func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

// normalizeResource canonicalizes a resource key shared by RegisterPolicy and
// policyFor: case-insensitive, separators (underscores/hyphens/spaces/etc.)
// removed, leaving only letters and digits. "UserProfile" and "user_profile"
// therefore map to "userprofile".
func normalizeResource(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}
