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

var (
	policiesMu sync.RWMutex
	policies   = map[string]Policy{}
)

// RegisterPolicy registers p for the given resource name (e.g. "post" →
// PostPolicy{}). Resource names are canonicalized by lowercasing and dropping
// separators, so "UserProfile", "user_profile", "user-profile" and
// "userprofile" all address the same policy key. Registering an existing
// canonical key replaces the previous policy; passing nil removes it. Type
// lookup in Can matches the resource's Go type name (or the pointed-to type
// name for pointers) against this canonical key.
func RegisterPolicy(resource string, p Policy) {
	key := normalizeResource(resource)
	if key == "" {
		return
	}
	policiesMu.Lock()
	defer policiesMu.Unlock()
	if isNilValue(p) {
		delete(policies, key)
		return
	}
	policies[key] = p
}

// Can authorizes action on a resource instance for id.
//
// If a Policy is registered for the resource's type, it makes the decision
// (resource-level authorization); otherwise authorization falls back to RBAC
// permission codes via CheckContext (or legacy Check for custom authorizers).
// A nil identity always returns false; a nil authorizer with no matching policy
// returns false. Errors are collapsed to false for this legacy bool API; use
// CanContext to observe provider/cache unavailability.
// The auth package does not import router.
func Can(id *support.Identity, authorizer Authorizer, action string, resource any) bool {
	ok, _ := CanContext(context.Background(), id, authorizer, action, resource)
	return ok
}

// CanContext is the context-aware form of Can. Policy decisions have no
// availability error; RBAC fallback propagates ErrAuthorizerUnavailable from
// context-aware authorizers.
func CanContext(ctx context.Context, id *support.Identity, authorizer Authorizer, action string, resource any) (bool, error) {
	if id == nil {
		return false, nil
	}
	if p, ok := policyFor(resource); ok {
		return p.Authorize(id, action, resource), nil
	}
	if isNilValue(authorizer) {
		return false, nil
	}
	return CheckContext(ctx, authorizer, id, []string{action})
}

func policyFor(resource any) (Policy, bool) {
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
	policiesMu.RLock()
	p, ok := policies[normalizeResource(name)]
	policiesMu.RUnlock()
	return p, ok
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
