// Package session provides a lightweight server-side session: the cookie
// carries only an opaque ID (crypt.Random), values live in the framework cache
// (gocache backend), and TTL is refreshed on save - session.md.
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/crypt"
)

const (
	sessionKeyPrefix   = cache.KeyPrefixSession
	sessionIDBytes     = 32
	sessionInstanceKey = "axon:session:current"
)

// Session is one server-side session. Set/Delete record a pending delta so
// Save can merge this request's changes with concurrent requests' changes
// under a per-session lock instead of overwriting the whole value map.
type Session struct {
	store  cache.CacheInterface
	id     string
	values map[string]any
	dirty  bool

	manager *Manager
	gc      *gin.Context
	mu      sync.Mutex

	pendingSet map[string]any
	pendingDel map[string]struct{}
	fresh      bool
	destroyed  bool
	invalid    bool // store entry vanished (expired/destroyed/rotated by another request)
	idErr      error
}

// ID returns the opaque session ID.
func (s *Session) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id
}

// Get returns the value stored under key.
func (s *Session) Get(key string) (any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[key]
	return v, ok
}

// Touch marks the session for save without changing its values, so a handler
// can explicitly refresh TTL/cookie state (formerly an implicit side effect of
// every request).
func (s *Session) Touch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.destroyed || s.invalid {
		return
	}
	s.dirty = true
}

// Set stores v under key; it is persisted on the next Save.
func (s *Session) Set(key string, v any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.destroyed || s.invalid {
		return
	}
	if s.values == nil {
		s.values = make(map[string]any)
	}
	s.values[key] = v
	if s.pendingDel != nil {
		delete(s.pendingDel, key)
	}
	if s.pendingSet == nil {
		s.pendingSet = make(map[string]any)
	}
	s.pendingSet[key] = v
	s.dirty = true
}

// Delete removes key; the deletion is persisted on the next Save.
func (s *Session) Delete(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.destroyed || s.invalid {
		return
	}
	delete(s.values, key)
	if s.pendingSet != nil {
		delete(s.pendingSet, key)
	}
	if s.pendingDel == nil {
		s.pendingDel = make(map[string]struct{})
	}
	s.pendingDel[key] = struct{}{}
	s.dirty = true
}

// Save merges pending changes into the stored session under a per-session lock
// and refreshes its TTL. Concurrent saves of the same session are serialized
// and merged field-by-field, so disjoint writes do not overwrite each other.
// A lock loss or unlock failure is returned to the caller.
func (s *Session) Save() error {
	return s.saveContext(s.requestContext())
}

func (s *Session) requestContext() context.Context {
	if s != nil && s.gc != nil && s.gc.Request != nil {
		return s.gc.Request.Context()
	}
	return context.Background()
}

func (s *Session) saveContext(ctx context.Context) (err error) {
	if s.manager == nil {
		return errors.New("session: missing manager")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.destroyed || s.invalid {
		return nil
	}
	if !s.dirty {
		return nil
	}
	if s.idErr != nil {
		return s.idErr
	}
	if s.id == "" {
		return errors.New("session: empty id")
	}
	handle, err := s.manager.lockSessionContext(ctx, s.id)
	if err != nil {
		return err
	}
	defer func() {
		if uerr := handle.Unlock(); uerr != nil {
			if err == nil {
				err = uerr
			} else {
				err = errors.Join(err, uerr)
			}
		}
	}()
	workCtx := handle.Context()
	if lost := handle.LockLost(); lost != nil {
		return lost
	}

	latest, ok, lerr := s.manager.loadContext(workCtx, s.id)
	if lerr != nil {
		// Backend read failure: keep pending changes and keep the session
		// valid so a transient outage cannot discard writes or rotate state.
		return lerr
	}
	base := latest
	if !ok {
		if !s.fresh {
			if lost := handle.LockLost(); lost != nil {
				return lost
			}
			// Existing session expired or was destroyed/rotated by another
			// request; never write its ID back (that would undo Destroy or
			// re-validate a pre-rotation ID). Drop pending changes and let
			// Manager.Save clear the stale cookie.
			s.invalid = true
			s.pendingSet = nil
			s.pendingDel = nil
			s.dirty = false
			return nil
		}
		base = make(map[string]any)
	}
	merged := applyDelta(base, s.pendingDel, s.pendingSet)
	if err := s.manager.storeValuesContext(workCtx, s.id, merged); err != nil {
		return err
	}
	if lost := handle.LockLost(); lost != nil {
		return lost
	}
	s.values = merged
	s.pendingSet = nil
	s.pendingDel = nil
	s.dirty = false
	s.fresh = false
	return nil
}

// Destroy deletes the stored session, marks it unusable, and clears the
// session cookie on the request that loaded it. A lock loss or unlock failure
// is returned to the caller.
func (s *Session) Destroy() error {
	return s.destroyContext(s.requestContext())
}

func (s *Session) destroyContext(ctx context.Context) (err error) {
	if s.manager == nil {
		return errors.New("session: missing manager")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.destroyed {
		return nil
	}
	if s.id != "" {
		handle, lerr := s.manager.lockSessionContext(ctx, s.id)
		if lerr != nil {
			return lerr
		}
		defer func() {
			if uerr := handle.Unlock(); uerr != nil {
				if err == nil {
					err = uerr
				} else {
					err = errors.Join(err, uerr)
				}
			}
		}()
		workCtx := handle.Context()
		if lost := handle.LockLost(); lost != nil {
			return lost
		}
		if err = s.manager.deleteContext(workCtx, s.id); err != nil {
			return err
		}
		if lost := handle.LockLost(); lost != nil {
			return lost
		}
	}
	s.destroyed = true
	s.values = make(map[string]any)
	s.pendingSet = nil
	s.pendingDel = nil
	s.dirty = false
	if s.gc != nil {
		s.manager.clearCookie(s.gc)
	}
	return nil
}

// Regenerate rotates the session ID while preserving its data (call after
// login/privilege elevation to prevent session fixation). The old store entry
// is removed, the data is written under the new ID, and the cookie is updated
// when the session is bound to a request. A lock loss or unlock failure is
// returned to the caller.
func (s *Session) Regenerate() error {
	return s.regenerateContext(s.requestContext())
}

func (s *Session) regenerateContext(ctx context.Context) (err error) {
	if s.manager == nil {
		return errors.New("session: missing manager")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.destroyed {
		return errors.New("session: session destroyed")
	}
	if s.invalid {
		return errors.New("session: session invalidated")
	}
	if s.idErr != nil {
		return s.idErr
	}
	newID, err := crypt.Random(sessionIDBytes)
	if err != nil {
		return fmt.Errorf("session: generate id: %w", err)
	}
	oldID := s.id
	workCtx := ctx
	var handle *sessionLockHandle
	if oldID != "" {
		handle, err = s.manager.lockSessionContext(ctx, oldID)
		if err != nil {
			return err
		}
		defer func() {
			if uerr := handle.Unlock(); uerr != nil {
				if err == nil {
					err = uerr
				} else {
					err = errors.Join(err, uerr)
				}
			}
		}()
		workCtx = handle.Context()
		if lost := handle.LockLost(); lost != nil {
			return lost
		}
	}
	latest, ok, lerr := s.manager.loadContext(workCtx, oldID)
	if lerr != nil {
		// Backend read failure: do not mark the session invalid or drop its
		// pending delta; the caller can retry once storage recovers.
		return lerr
	}
	base := latest
	if !ok {
		if !s.fresh {
			if handle != nil {
				if lost := handle.LockLost(); lost != nil {
					return lost
				}
			}
			// The stored session vanished (expired, destroyed, or rotated by a
			// concurrent request); never mint a new ID from the stale snapshot
			// and never emit a deletion cookie that could clobber the newer one.
			s.invalid = true
			s.pendingSet = nil
			s.pendingDel = nil
			s.dirty = false
			if s.gc != nil {
				s.manager.removeCookieHeader(s.gc)
			}
			return errors.New("session: session invalidated")
		}
		base = cloneValues(s.values)
	}
	merged := applyDelta(base, s.pendingDel, s.pendingSet)
	if err := s.manager.storeValuesContext(workCtx, newID, merged); err != nil {
		return err
	}
	if handle != nil {
		if lost := handle.LockLost(); lost != nil {
			cleanupCtx := context.WithoutCancel(ctx)
			_ = s.manager.deleteContext(cleanupCtx, newID)
			return lost
		}
	}
	if oldID != "" {
		if err := s.manager.deleteContext(workCtx, oldID); err != nil {
			// Roll back the new entry so the old session stays usable.
			cleanupCtx := context.WithoutCancel(ctx)
			_ = s.manager.deleteContext(cleanupCtx, newID)
			return err
		}
		if handle != nil {
			if lost := handle.LockLost(); lost != nil {
				return lost
			}
		}
	}
	s.id = newID
	s.values = merged
	s.pendingSet = nil
	s.pendingDel = nil
	s.dirty = false
	s.fresh = false
	if s.gc != nil {
		s.manager.writeCookie(s.gc, newID)
	}
	return nil
}

func (s *Session) isDestroyed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.destroyed
}

func (s *Session) isInvalid() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invalid
}

func (s *Session) state() (destroyed, invalid, dirty, fresh bool, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.destroyed, s.invalid, s.dirty, s.fresh, s.id
}

func applyDelta(base map[string]any, del map[string]struct{}, set map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(set))
	for k, v := range base {
		out[k] = v
	}
	for k := range del {
		delete(out, k)
	}
	for k, v := range set {
		out[k] = v
	}
	return out
}

func cloneValues(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// marshalValues encodes session values with the framework JSON encoding.
func marshalValues(values map[string]any) (string, error) {
	if values == nil {
		values = map[string]any{}
	}
	b, err := json.Marshal(values)
	if err != nil {
		return "", fmt.Errorf("session: encode values: %w", err)
	}
	return string(b), nil
}

func unmarshalValues(raw any) (map[string]any, bool) {
	var b []byte
	switch v := raw.(type) {
	case string:
		b = []byte(v)
	case []byte:
		b = v
	default:
		return nil, false
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, false
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, true
}
