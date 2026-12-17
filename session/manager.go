package session

import (
	"context"
	"errors"
	"fmt"
	nethttp "net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/crypt"
)

const (
	defaultSessionTTL = 7200 * time.Second
	defaultCookieName = "axon_session"
	defaultCookiePath = "/"

	sessionLockPrefix = "session:lock:"
	sessionLockTTL    = 30 * time.Second
	sessionLockWait   = 5 * time.Second
)

// Manager creates and persists sessions backed by the framework cache. It is a
// leaf package (imports gin, not router) so both middleware and router can use
// it without an import cycle.
type Manager struct {
	store cache.CacheInterface
	opts  config.SessionConfig

	ttl        time.Duration
	cookieName string
	path       string
	sameSite   nethttp.SameSite

	mu    sync.Mutex
	locks map[string]*sessionLock
}

// sessionLock is a refcounted per-session mutex; the map entry is removed once
// no goroutine holds or waits on it.
type sessionLock struct {
	mu   sync.Mutex
	refs int
}

// New builds a session manager. Zero-valued cookie fields fall back to
// defaults (cookie name "axon_session", path "/", TTL 7200s, SameSite lax).
func New(store cache.CacheInterface, cfg config.SessionConfig) *Manager {
	ttl := time.Duration(cfg.TTL) * time.Second
	if ttl <= 0 {
		ttl = defaultSessionTTL
	}
	cookieName := cfg.CookieName
	if cookieName == "" {
		cookieName = defaultCookieName
	}
	path := cfg.Path
	if path == "" {
		path = defaultCookiePath
	}
	return &Manager{
		store:      store,
		opts:       cfg,
		ttl:        ttl,
		cookieName: cookieName,
		path:       path,
		sameSite:   parseSameSite(cfg.SameSite),
		locks:      make(map[string]*sessionLock),
	}
}

// SetCache replaces the backing cache for subsequent session loads/saves.
// Bootstrap calls it during provider-time SetCache propagation, before
// requests are served.
func (m *Manager) SetCache(store cache.CacheInterface) {
	if m == nil {
		return
	}
	m.store = store
}

// From resolves the request's session from the session cookie and the cache.
// A missing/expired/invalid cookie produces a fresh session (saved with a new
// ID on the next Save). The resolved session is cached on the gin.Context so
// repeated From calls in one request return the same *Session.
func (m *Manager) From(gc *gin.Context) *Session {
	if gc == nil {
		return m.newSession(nil, "", nil)
	}
	if v, ok := gc.Get(sessionInstanceKey); ok {
		if s, ok := v.(*Session); ok {
			return s
		}
	}
	var (
		id     string
		values map[string]any
		fresh  = true
	)
	if cookie, err := gc.Cookie(m.cookieName); err == nil && cookie != "" {
		if vals, ok := m.load(cookie); ok {
			id = cookie
			values = vals
			fresh = false
		}
	}
	var s *Session
	if fresh {
		s = m.newSession(gc, "", nil)
	} else {
		s = &Session{
			store:   m.store,
			id:      id,
			values:  values,
			manager: m,
			gc:      gc,
		}
	}
	// Bind a fresh session cookie before the handler chain runs: once a handler
	// writes the response, headers are already flushed and a Set-Cookie added
	// afterwards would be lost. Loaded sessions defer their refresh cookie to
	// SyncCookie (before the response is written) so a concurrent
	// Regenerate/Destroy cannot be overwritten by a stale in-flight request.
	if s.id != "" && s.fresh {
		m.writeCookie(gc, s.id)
	}
	gc.Set(sessionInstanceKey, s)
	return s
}

// SyncCookie writes the current session cookie just before response headers are
// flushed. Loaded sessions are re-checked against the store so a request that
// loaded an old ID cannot re-set it (or delete a new cookie) after another
// request rotated/destroyed the session; fresh sessions are written
// unconditionally (saved after the handler).
func (m *Manager) SyncCookie(gc *gin.Context, s *Session) {
	if m == nil || gc == nil || s == nil {
		return
	}
	s.mu.Lock()
	destroyed, invalid, fresh, id := s.destroyed, s.invalid, s.fresh, s.id
	s.mu.Unlock()
	if destroyed || invalid || id == "" {
		// Destroy() already emitted the clearing cookie; a stale session must
		// not touch another request's freshly rotated cookie.
		return
	}
	if !fresh {
		if _, ok := m.load(id); !ok {
			m.removeCookieHeader(gc)
			return
		}
	}
	m.writeCookie(gc, id)
}

// removeCookieHeader drops this manager's session cookie from Set-Cookie
// without emitting a deletion (which would clobber a newer concurrent cookie).
func (m *Manager) removeCookieHeader(gc *gin.Context) {
	if gc == nil || m == nil {
		return
	}
	h := gc.Writer.Header()
	prefix := m.cookieName + "="
	existing := append([]string(nil), h.Values("Set-Cookie")...)
	removed := false
	h.Del("Set-Cookie")
	for _, v := range existing {
		if strings.HasPrefix(v, prefix) {
			removed = true
			continue
		}
		h.Add("Set-Cookie", v)
	}
	if !removed {
		// Del/Add already rebuilt the same list; nothing else to do.
		return
	}
}

func (m *Manager) newSession(gc *gin.Context, id string, values map[string]any) *Session {
	s := &Session{
		store:   m.store,
		id:      id,
		values:  values,
		manager: m,
		gc:      gc,
		fresh:   true,
	}
	if s.values == nil {
		s.values = make(map[string]any)
	}
	if s.id == "" {
		newID, err := crypt.Random(sessionIDBytes)
		if err != nil {
			s.idErr = fmt.Errorf("session: generate id: %w", err)
		} else {
			s.id = newID
		}
	}
	return s
}

// Save persists the session (merging pending changes and refreshing TTL) and
// writes the session cookie. A destroyed session clears the cookie instead.
func (m *Manager) Save(gc *gin.Context, s *Session) error {
	if s == nil {
		return errors.New("session: nil session")
	}
	if err := s.Save(); err != nil {
		return err
	}
	if gc == nil {
		return nil
	}
	if s.isDestroyed() {
		// Explicit Destroy by this request: clear the browser cookie.
		m.clearCookie(gc)
		return nil
	}
	if s.isInvalid() {
		// The loaded session vanished because another request rotated or
		// destroyed it. Never emit a deletion cookie here: that would clobber
		// the newer cookie written by the concurrent request.
		m.removeCookieHeader(gc)
		return nil
	}
	m.writeCookie(gc, s.ID())
	return nil
}

func (m *Manager) load(id string) (map[string]any, bool) {
	if m == nil || m.store == nil || id == "" {
		return nil, false
	}
	raw, ok := m.store.Get(context.Background(), sessionKeyPrefix+id)
	if !ok {
		return nil, false
	}
	return unmarshalValues(raw)
}

func (m *Manager) storeValues(id string, values map[string]any) error {
	if m == nil || m.store == nil {
		return errors.New("session: cache is required")
	}
	encoded, err := marshalValues(values)
	if err != nil {
		return err
	}
	if err := m.store.Set(context.Background(), sessionKeyPrefix+id, encoded, m.ttl); err != nil {
		return fmt.Errorf("session: store values: %w", err)
	}
	return nil
}

func (m *Manager) delete(id string) error {
	if m == nil || m.store == nil {
		return errors.New("session: cache is required")
	}
	if id == "" {
		return nil
	}
	if err := m.store.Delete(context.Background(), sessionKeyPrefix+id); err != nil {
		return fmt.Errorf("session: delete: %w", err)
	}
	return nil
}

// lockSession serializes a session's read-merge-write across goroutines (local
// lock) and, when the cache supports AtomicLockStore, across instances sharing
// the backend (SET NX + owner-checked release).
func (m *Manager) lockSession(id string) (func(), error) {
	unlockLocal := m.lockFor(id)
	unlockDist, err := m.lockDistributed(id)
	if err != nil {
		unlockLocal()
		return nil, err
	}
	return func() {
		unlockDist()
		unlockLocal()
	}, nil
}

// lockDistributed acquires the cache-backed lock for id when the backend
// implements AtomicLockStore. Backends without the capability fall back to the
// local per-session mutex only.
func (m *Manager) lockDistributed(id string) (func(), error) {
	if m == nil || m.store == nil || id == "" {
		return func() {}, nil
	}
	ls, ok := m.store.(cache.AtomicLockStore)
	if !ok {
		return func() {}, nil
	}
	token, err := crypt.Random(16)
	if err != nil {
		return nil, fmt.Errorf("session: lock token: %w", err)
	}
	key := sessionLockPrefix + id
	deadline := time.Now().Add(sessionLockWait)
	for {
		acquired, err := ls.SetNX(context.Background(), key, token, sessionLockTTL)
		if err != nil {
			return nil, fmt.Errorf("session: lock: %w", err)
		}
		if acquired {
			return func() {
				_, _ = ls.CompareAndDelete(context.Background(), key, token)
			}, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("session: lock timeout")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// lockFor acquires the per-session local mutex and returns its unlock function.
func (m *Manager) lockFor(id string) func() {
	m.mu.Lock()
	if m.locks == nil {
		m.locks = make(map[string]*sessionLock)
	}
	l := m.locks[id]
	if l == nil {
		l = &sessionLock{}
		m.locks[id] = l
	}
	l.refs++
	m.mu.Unlock()

	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		m.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(m.locks, id)
		}
		m.mu.Unlock()
	}
}

func (m *Manager) writeCookie(gc *gin.Context, id string) {
	if gc == nil || id == "" {
		return
	}
	maxAge := int(m.ttl / time.Second)
	if maxAge < 1 {
		maxAge = 1
	}
	m.setCookieHeader(gc, &nethttp.Cookie{
		Name:     m.cookieName,
		Value:    id,
		Path:     m.path,
		Domain:   m.opts.Domain,
		MaxAge:   maxAge,
		HttpOnly: m.opts.HttpOnly,
		Secure:   m.opts.Secure,
		SameSite: m.sameSite,
	})
}

func (m *Manager) clearCookie(gc *gin.Context) {
	if gc == nil {
		return
	}
	m.setCookieHeader(gc, &nethttp.Cookie{
		Name:     m.cookieName,
		Value:    "",
		Path:     m.path,
		Domain:   m.opts.Domain,
		MaxAge:   -1,
		HttpOnly: m.opts.HttpOnly,
		Secure:   m.opts.Secure,
		SameSite: m.sameSite,
	})
}

// setCookieHeader replaces this manager's cookie in Set-Cookie while leaving
// other cookies (e.g. auth cookies) untouched, so repeated writes in one
// request do not emit duplicate headers.
func (m *Manager) setCookieHeader(gc *gin.Context, cookie *nethttp.Cookie) {
	h := gc.Writer.Header()
	prefix := m.cookieName + "="
	existing := append([]string(nil), h.Values("Set-Cookie")...)
	h.Del("Set-Cookie")
	for _, v := range existing {
		if strings.HasPrefix(v, prefix) {
			continue
		}
		h.Add("Set-Cookie", v)
	}
	nethttp.SetCookie(gc.Writer, cookie)
}

func parseSameSite(v string) nethttp.SameSite {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "strict":
		return nethttp.SameSiteStrictMode
	case "none":
		return nethttp.SameSiteNoneMode
	default:
		return nethttp.SameSiteLaxMode
	}
}
