package database

import (
	"sync/atomic"
)

// atomicString is a tiny race-free string holder for the package-level ID
// strategy (sync/atomic.Value needs a comparable type; string is fine but this
// is more explicit and avoids boxing concerns).
type atomicString struct {
	v atomic.Value
}

func (a *atomicString) Store(s string) { a.v.Store(s) }

func (a *atomicString) Load() string {
	if s, ok := a.v.Load().(string); ok {
		return s
	}
	return ""
}
