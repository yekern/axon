package crypt

import "sync/atomic"

// Scope is an explicit cipher scope owned by an Application. It lets callers
// avoid the package-level compatibility default (crypt.Default) and select a
// per-Application cipher deterministically.
type Scope struct {
	current atomic.Pointer[Cipher]
}

// NewScope builds a scope with an optional initial cipher.
func NewScope(c *Cipher) *Scope {
	s := &Scope{}
	s.current.Store(c)
	return s
}

// Default returns the scope's current cipher (nil when unset).
func (s *Scope) Default() *Cipher {
	if s == nil {
		return nil
	}
	return s.current.Load()
}

// SetDefault replaces the scope's cipher.
func (s *Scope) SetDefault(c *Cipher) {
	if s == nil {
		return
	}
	s.current.Store(c)
}

// CompareAndSwapDefault replaces old with next only when old is still current.
func (s *Scope) CompareAndSwapDefault(old, next *Cipher) bool {
	if s == nil {
		return false
	}
	return s.current.CompareAndSwap(old, next)
}
