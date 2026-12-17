package crypt

import (
	"sort"
	"sync"
	"sync/atomic"
)

// Scope is an explicit cipher scope owned by an Application. It lets callers
// avoid the package-level compatibility default (crypt.Default) and select a
// per-Application cipher deterministically.
type Scope struct {
	mu      sync.Mutex
	current atomic.Pointer[Cipher]
}

type cipherRegistryEntry struct {
	cipher *Cipher
	refs   int
	// base marks a cipher registered by standalone NewCipher compatibility.
	// It keeps a cipher discoverable for contextless reads until the cipher is
	// adopted by a Scope/Application or explicitly unregistered.
	base bool
}

var (
	registeredCipherMu sync.RWMutex
	cipherRegistry     = map[*Cipher]*cipherRegistryEntry{}
	// keyIDRegistry maps each key id to all live ciphers containing that key,
	// so releasing one cipher can fall back to another live keyring sharing the
	// same key id.
	keyIDRegistry = map[string]map[*Cipher]struct{}{}
)

// registerCipher indexes every key id in c's keyring so contextless scans
// (GORM sql.Scanner) can resolve v3 ciphertext metadata to the exact key that
// produced it, independent of the process-global Default cipher. Repeated
// calls are idempotent; a standalone cipher starts registered as a compatibility
// base entry with zero retain references.
func registerCipher(c *Cipher) {
	if c == nil || len(c.entries) == 0 {
		return
	}
	registeredCipherMu.Lock()
	defer registeredCipherMu.Unlock()
	ensureCipherEntryLocked(c, true)
}

func ensureCipherEntryLocked(c *Cipher, base bool) *cipherRegistryEntry {
	if e, ok := cipherRegistry[c]; ok {
		return e
	}
	e := &cipherRegistryEntry{cipher: c, base: base}
	cipherRegistry[c] = e
	for _, entry := range c.entries {
		set := keyIDRegistry[entry.id]
		if set == nil {
			set = make(map[*Cipher]struct{})
			keyIDRegistry[entry.id] = set
		}
		set[c] = struct{}{}
	}
	return e
}

func removeCipherLocked(c *Cipher) {
	delete(cipherRegistry, c)
	for _, entry := range c.entries {
		set := keyIDRegistry[entry.id]
		delete(set, c)
		if len(set) == 0 {
			delete(keyIDRegistry, entry.id)
		}
	}
}

// AdoptCipher transfers a standalone cipher to an explicit owner (a Scope or
// Application). Once adopted, the cipher is removed from the registry when all
// retain references are released.
func AdoptCipher(c *Cipher) {
	if c == nil {
		return
	}
	registeredCipherMu.Lock()
	defer registeredCipherMu.Unlock()
	ensureCipherEntryLocked(c, false).base = false
}

// RetainCipher adds one explicit ownership reference to c, keeping its key ids
// registered for old ciphertext reads until a matching ReleaseCipher.
func RetainCipher(c *Cipher) {
	if c == nil || len(c.entries) == 0 {
		return
	}
	registeredCipherMu.Lock()
	defer registeredCipherMu.Unlock()
	e := ensureCipherEntryLocked(c, false)
	e.refs++
}

// ReleaseCipher releases one retain reference. When the last reference is
// released on an adopted cipher, its key ids are removed from the registry.
// Base-only standalone ciphers remain registered for compatibility until
// UnregisterCipher or adoption by a Scope/Application.
func ReleaseCipher(c *Cipher) {
	if c == nil {
		return
	}
	registeredCipherMu.Lock()
	defer registeredCipherMu.Unlock()
	e, ok := cipherRegistry[c]
	if !ok {
		return
	}
	if e.refs > 0 {
		e.refs--
	}
	if e.refs == 0 && !e.base {
		removeCipherLocked(c)
	}
}

// UnregisterCipher explicitly removes c and all of its key ids from the
// registry, regardless of retain count. It exists for global compatibility
// callers/tests that created ciphers directly without a Scope lifecycle.
func UnregisterCipher(c *Cipher) {
	if c == nil {
		return
	}
	registeredCipherMu.Lock()
	defer registeredCipherMu.Unlock()
	removeCipherLocked(c)
}

// RegisteredKeyIDs returns the sorted key ids currently discoverable by
// contextless v3 decrypt scans. It is an observability helper for tests and
// diagnostics.
func RegisteredKeyIDs() []string {
	registeredCipherMu.RLock()
	defer registeredCipherMu.RUnlock()
	out := make([]string, 0, len(keyIDRegistry))
	for id := range keyIDRegistry {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// RegisteredCipherCount returns the number of distinct ciphers currently held
// by the registry.
func RegisteredCipherCount() int {
	registeredCipherMu.RLock()
	defer registeredCipherMu.RUnlock()
	return len(cipherRegistry)
}

// CipherRefCount returns the current explicit retain count for c (0 for an
// unregistered cipher or standalone base-only cipher).
func CipherRefCount(c *Cipher) int {
	registeredCipherMu.RLock()
	defer registeredCipherMu.RUnlock()
	if e, ok := cipherRegistry[c]; ok {
		return e.refs
	}
	return 0
}

// CipherRegistered reports whether c is currently discoverable in the
// key-id registry. Closed Application ciphers return false after release.
func CipherRegistered(c *Cipher) bool {
	if c == nil {
		return false
	}
	registeredCipherMu.RLock()
	defer registeredCipherMu.RUnlock()
	_, ok := cipherRegistry[c]
	return ok
}

func cipherForKeyID(id string) *Cipher {
	if id == "" {
		return nil
	}
	registeredCipherMu.RLock()
	defer registeredCipherMu.RUnlock()
	for c := range keyIDRegistry[id] {
		return c
	}
	return nil
}

// NewScope builds a scope with an optional initial cipher. The scope retains
// the cipher until it is replaced or cleared via SetDefault(nil)/Close.
func NewScope(c *Cipher) *Scope {
	s := &Scope{}
	s.SetDefault(c)
	return s
}

// Default returns the scope's current cipher (nil when unset).
func (s *Scope) Default() *Cipher {
	if s == nil {
		return nil
	}
	return s.current.Load()
}

// SetDefault replaces the scope's cipher, retaining the new cipher and
// releasing the previous one.
func (s *Scope) SetDefault(c *Cipher) {
	if s == nil {
		return
	}
	s.mu.Lock()
	old := s.current.Load()
	if old == c {
		if c != nil {
			AdoptCipher(c)
		}
		s.mu.Unlock()
		return
	}
	if c != nil {
		AdoptCipher(c)
		RetainCipher(c)
	}
	s.current.Store(c)
	s.mu.Unlock()
	if old != nil {
		ReleaseCipher(old)
	}
}

// CompareAndSwapDefault replaces old with next only when old is still current.
func (s *Scope) CompareAndSwapDefault(old, next *Cipher) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	cur := s.current.Load()
	if cur != old {
		s.mu.Unlock()
		return false
	}
	if cur == next {
		if next != nil {
			AdoptCipher(next)
		}
		s.mu.Unlock()
		return true
	}
	if next != nil {
		AdoptCipher(next)
		RetainCipher(next)
	}
	s.current.Store(next)
	s.mu.Unlock()
	if old != nil {
		ReleaseCipher(old)
	}
	return true
}

// Close releases the scope's current cipher reference.
func (s *Scope) Close() {
	if s == nil {
		return
	}
	s.SetDefault(nil)
}
