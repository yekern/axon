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
	"github.com/yekern/axon/lease"
)

const (
	defaultSessionTTL = 7200 * time.Second
	defaultCookieName = "axon_session"
	defaultCookiePath = "/"

	sessionLockPrefix = cache.KeyPrefixSessionLock
	// The session lock TTL is renewed by a heartbeat every TTL/3 while the
	// critical section runs. Acquisition waits at most half the TTL so waiters
	// are bounded relative to the lease and a stuck contender fails fast.
	sessionLockTTL         = 6 * time.Second
	sessionLockWait        = sessionLockTTL / 2
	sessionLockOpTimeout   = 2 * time.Second
	sessionLockRetryPeriod = 5 * time.Millisecond
	// sessionCacheOpTimeout bounds a single cache load/store/delete operation.
	// Caller contexts with earlier deadlines remain authoritative.
	sessionCacheOpTimeout = 5 * time.Second
)

var (
	errSessionLockTimeout = errors.New("session: lock timeout")
	errSessionLockLost    = errors.New("session: distributed lock lost")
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

	lockTTL        time.Duration
	lockWait       time.Duration
	lockOpTimeout  time.Duration
	cacheOpTimeout time.Duration

	mu    sync.Mutex
	locks map[string]*sessionLock
}

// sessionLock is a refcounted per-session mutex; the map entry is removed once
// no goroutine holds or waits on it.
type sessionLock struct {
	token chan struct{}
	refs  int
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
		store:          store,
		opts:           cfg,
		ttl:            ttl,
		cookieName:     cookieName,
		path:           path,
		sameSite:       parseSameSite(cfg.SameSite),
		lockTTL:        sessionLockTTL,
		lockWait:       sessionLockWait,
		lockOpTimeout:  sessionLockOpTimeout,
		cacheOpTimeout: sessionCacheOpTimeout,
		locks:          make(map[string]*sessionLock),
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
// A missing/expired/invalid cookie produces a fresh in-memory session; it does
// not write a cookie or store until the session is modified/Touched and saved.
// The resolved session is cached on the gin.Context so repeated From calls in
// one request return the same *Session. On a cache backend failure From returns
// nil so callers do not mistake the outage for a fresh anonymous session;
// middleware should use FromWithError to fail closed with an explicit error.
func (m *Manager) From(gc *gin.Context) *Session {
	s, err := m.FromWithError(gc)
	if err != nil {
		return nil
	}
	return s
}

// FromWithError is From with the error-aware session-store read path. A true
// cache miss (expired/destroyed/absent cookie ID) still creates a fresh lazy
// session, while a backend read failure returns an error and never fabricates a
// new session, writes a cookie, or caches an errored session on the request.
func (m *Manager) FromWithError(gc *gin.Context) (*Session, error) {
	if gc == nil {
		return m.newSession(nil, "", nil), nil
	}
	if v, ok := gc.Get(sessionInstanceKey); ok {
		if s, ok := v.(*Session); ok {
			return s, nil
		}
	}
	var (
		id     string
		values map[string]any
		fresh  = true
	)
	if cookie, err := gc.Cookie(m.cookieName); err == nil && cookie != "" {
		vals, ok, lerr := m.loadContext(requestContext(gc), cookie)
		if lerr != nil {
			return nil, lerr
		}
		if ok {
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
	gc.Set(sessionInstanceKey, s)
	return s, nil
}

// SyncCookie persists pending session changes and writes the session cookie
// just before response headers are flushed. The cookie is only written after
// persistence succeeds (never before), and dirty loaded sessions are
// re-checked through the error-aware read path so a request that loaded an old
// ID cannot re-set a cookie after another request rotated/destroyed it. A
// backend error removes any in-flight session cookie header and is returned;
// callers must not treat it as success.
func (m *Manager) SyncCookie(gc *gin.Context, s *Session) error {
	if m == nil || gc == nil || s == nil {
		return nil
	}
	ctx := requestContext(gc)
	destroyed, invalid, dirty, fresh, id := s.state()
	if destroyed || invalid || id == "" || !dirty {
		return nil
	}
	if !fresh {
		_, ok, err := m.loadContext(ctx, id)
		if err != nil {
			m.removeCookieHeader(gc)
			return err
		}
		if !ok {
			m.removeCookieHeader(gc)
			return nil
		}
	}
	if err := s.saveContext(ctx); err != nil {
		m.removeCookieHeader(gc)
		return err
	}
	if s.isDestroyed() {
		m.clearCookie(gc)
		return nil
	}
	if s.isInvalid() {
		m.removeCookieHeader(gc)
		return nil
	}
	m.writeCookie(gc, s.ID())
	return nil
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

// Save persists a dirty session (merging pending changes and refreshing TTL)
// and writes the session cookie; untouched sessions are a no-op. A destroyed
// session clears the cookie, and an invalidated loaded session removes only
// its in-flight cookie header without clobbering a concurrent rotation.
func (m *Manager) Save(gc *gin.Context, s *Session) error {
	if s == nil {
		return errors.New("session: nil session")
	}
	destroyed, invalid, dirty, _, _ := s.state()
	if destroyed {
		if gc != nil {
			m.clearCookie(gc)
		}
		return nil
	}
	if invalid {
		if gc != nil {
			m.removeCookieHeader(gc)
		}
		return nil
	}
	if !dirty {
		return nil
	}
	ctx := requestContext(gc)
	if gc == nil {
		ctx = s.requestContext()
	}
	if err := s.saveContext(ctx); err != nil {
		return err
	}
	if s.isDestroyed() {
		if gc != nil {
			m.clearCookie(gc)
		}
		return nil
	}
	if s.isInvalid() {
		if gc != nil {
			m.removeCookieHeader(gc)
		}
		return nil
	}
	if gc != nil {
		m.writeCookie(gc, s.ID())
	}
	return nil
}

func requestContext(gc *gin.Context) context.Context {
	if gc != nil && gc.Request != nil {
		return gc.Request.Context()
	}
	return context.Background()
}

func (m *Manager) effectiveCacheOpTimeout() time.Duration {
	if m != nil && m.cacheOpTimeout > 0 {
		return m.cacheOpTimeout
	}
	return sessionCacheOpTimeout
}

func (m *Manager) cacheContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, m.effectiveCacheOpTimeout())
}

func (m *Manager) load(id string) (map[string]any, bool, error) {
	return m.loadContext(context.Background(), id)
}

func (m *Manager) loadContext(parent context.Context, id string) (map[string]any, bool, error) {
	if m == nil || m.store == nil || id == "" {
		return nil, false, nil
	}
	ctx, cancel := m.cacheContext(parent)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, false, fmt.Errorf("session: load: %w", err)
	}
	res := cache.Fetch(ctx, m.store, sessionKeyPrefix+id)
	if err := ctx.Err(); err != nil {
		return nil, false, fmt.Errorf("session: load: %w", err)
	}
	switch res.Status {
	case cache.ReadUnavailable:
		return nil, false, fmt.Errorf("session: load: %w", res.Err)
	case cache.ReadHit:
		values, ok := unmarshalValues(res.Value)
		if !ok {
			// Corrupt session JSON follows the existing miss policy.
			return nil, false, nil
		}
		return values, true, nil
	default:
		// Miss and corrupt cache payloads both resolve as an absent session.
		return nil, false, nil
	}
}

func (m *Manager) storeValues(id string, values map[string]any) error {
	return m.storeValuesContext(context.Background(), id, values)
}

func (m *Manager) storeValuesContext(parent context.Context, id string, values map[string]any) error {
	if m == nil || m.store == nil {
		return errors.New("session: cache is required")
	}
	encoded, err := marshalValues(values)
	if err != nil {
		return err
	}
	ctx, cancel := m.cacheContext(parent)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("session: store values: %w", err)
	}
	if err := m.store.Set(ctx, sessionKeyPrefix+id, encoded, m.ttl); err != nil {
		return fmt.Errorf("session: store values: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("session: store values: %w", err)
	}
	return nil
}

func (m *Manager) delete(id string) error {
	return m.deleteContext(context.Background(), id)
}

func (m *Manager) deleteContext(parent context.Context, id string) error {
	if m == nil || m.store == nil {
		return errors.New("session: cache is required")
	}
	if id == "" {
		return nil
	}
	ctx, cancel := m.cacheContext(parent)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("session: delete: %w", err)
	}
	if err := m.store.Delete(ctx, sessionKeyPrefix+id); err != nil {
		return fmt.Errorf("session: delete: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("session: delete: %w", err)
	}
	return nil
}

// lockSession serializes a session's read-merge-write across goroutines (local
// lock) and, when the cache supports AtomicLockStore, across instances sharing
// the backend (SET NX + owner-checked renewed lease + owner-checked release).
// The returned unlock function reports renewal loss and release failures so
// callers never silently continue after losing the cross-instance lock.
func (m *Manager) lockSession(id string) (func() error, error) {
	return m.lockSessionContext(context.Background(), id)
}

func (m *Manager) lockSessionContext(parent context.Context, id string) (func() error, error) {
	if parent == nil {
		parent = context.Background()
	}
	unlockLocal, err := m.lockForContext(parent, id)
	if err != nil {
		return nil, err
	}
	unlockDist, err := m.lockDistributedContext(parent, id)
	if err != nil {
		unlockLocal()
		return nil, err
	}
	return func() error {
		uerr := unlockDist()
		unlockLocal()
		return uerr
	}, nil
}

func (m *Manager) effectiveLockTTL() time.Duration {
	if m != nil && m.lockTTL > 0 {
		return m.lockTTL
	}
	return sessionLockTTL
}

func (m *Manager) effectiveLockWait() time.Duration {
	if m != nil && m.lockWait > 0 {
		return m.lockWait
	}
	return sessionLockWait
}

func (m *Manager) effectiveLockOpTimeout() time.Duration {
	d := sessionLockOpTimeout
	if m != nil && m.lockOpTimeout > 0 {
		d = m.lockOpTimeout
	}
	if ttl := m.effectiveLockTTL(); ttl > 0 && d > ttl {
		d = ttl
	}
	return d
}

func (m *Manager) lockRenewInterval() time.Duration {
	interval := m.effectiveLockTTL() / 3
	if interval < time.Millisecond {
		return time.Millisecond
	}
	return interval
}

// lockDistributed acquires the cache-backed lease for id when the backend
// implements AtomicLockStore, returning an unlock function that stops the
// unified heartbeat and reports loss/release errors. Backends without the
// capability fall back to the local per-session mutex only. Acquisition,
// heartbeat renewals and release all use bounded contexts.
func (m *Manager) lockDistributed(id string) (func() error, error) {
	return m.lockDistributedContext(context.Background(), id)
}

func (m *Manager) lockDistributedContext(parent context.Context, id string) (func() error, error) {
	noop := func() error { return nil }
	if m == nil || m.store == nil || id == "" {
		return noop, nil
	}
	if parent == nil {
		parent = context.Background()
	}
	ls, ok := m.store.(cache.AtomicLockStore)
	if !ok {
		return noop, nil
	}
	key := sessionLockPrefix + id
	ttl := m.effectiveLockTTL()
	wait := m.effectiveLockWait()
	l := lease.New(ls, key, ttl, lease.WithOpTimeout(m.effectiveLockOpTimeout()))
	if err := parent.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(parent, wait)
	defer cancel()
	for {
		acquired, err := l.Acquire(ctx)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				if parent.Err() != nil {
					return nil, parent.Err()
				}
				return nil, errSessionLockTimeout
			}
			return nil, fmt.Errorf("session: lock: %w", err)
		}
		if acquired {
			break
		}
		if ctx.Err() != nil {
			if parent.Err() != nil {
				return nil, parent.Err()
			}
			return nil, errSessionLockTimeout
		}
		timer := time.NewTimer(sessionLockRetryPeriod)
		select {
		case <-ctx.Done():
			timer.Stop()
			if parent.Err() != nil {
				return nil, parent.Err()
			}
			return nil, errSessionLockTimeout
		case <-timer.C:
		}
	}
	hb := l.StartHeartbeat(parent, lease.HeartbeatHooks{})
	var once sync.Once
	return func() error {
		var result error
		once.Do(func() {
			hb.Stop()
			if lostErr := hb.Err(); lostErr != nil || l.Lost() {
				if lostErr == nil {
					lostErr = lease.ErrLost
				}
				result = fmt.Errorf("%w: %v", errSessionLockLost, lostErr)
				return
			}
			relCtx, relCancel := context.WithTimeout(parent, m.effectiveLockOpTimeout())
			ok, err := l.Release(relCtx)
			relCancel()
			if err != nil {
				result = fmt.Errorf("session: unlock: %w", err)
				return
			}
			if !ok {
				result = fmt.Errorf("%w: %v", errSessionLockLost, lease.ErrLost)
			}
		})
		return result
	}, nil
}

// lockFor acquires the per-session local mutex and returns its unlock function.
func (m *Manager) lockFor(id string) func() {
	unlock, _ := m.lockForContext(context.Background(), id)
	return unlock
}

func (m *Manager) lockForContext(parent context.Context, id string) (func(), error) {
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.locks == nil {
		m.locks = make(map[string]*sessionLock)
	}
	l := m.locks[id]
	if l == nil {
		l = &sessionLock{token: make(chan struct{}, 1)}
		l.token <- struct{}{}
		m.locks[id] = l
	}
	l.refs++
	m.mu.Unlock()

	select {
	case <-l.token:
		var once sync.Once
		return func() {
			once.Do(func() {
				l.token <- struct{}{}
				m.releaseLock(id, l)
			})
		}, nil
	case <-parent.Done():
		m.releaseLock(id, l)
		return nil, parent.Err()
	}
}

func (m *Manager) releaseLock(id string, l *sessionLock) {
	m.mu.Lock()
	l.refs--
	if l.refs == 0 {
		delete(m.locks, id)
	}
	m.mu.Unlock()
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
