// Package support holds shared value types with zero dependencies, used
// across the framework (auth ↔ router ↔ middleware).
package support

import "time"

// Identity is the authenticated principal shared between auth and router.
// It carries identity only — permission codes are resolved at request time by
// the Authorizer and are deliberately NOT embedded here (see auth.md).
type Identity struct {
	UserID    string
	TenantID  string    // multi-tenant scope; empty when not multi-tenant
	Roles     []string  // optional role codes
	Guard     string    // JWT guard that authenticated this identity (namespaces permissions)
	ExpiresAt time.Time // access-token expiry (zero for non-token identities)
}
