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

	sessionLockPrefix = cache.KeyPrefixSessionLock
	// The session lock TTL is renewed by a heartbeat every TTL/3 while the
	// critical section runs. Acquisition waits at most half the TTL so waiters
	// are bounded relative to the lease and a stuck contender fails fast.
	sessionLockTTL         = 6 * time.Second
	sessionLockWait        = sessionLockTTL / 2
	sessionLockOpTimeout   = 2 * time.Second
	sessionLockRetryPeriod = 5 * time.Millisecond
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

	lockTTL       time.Duration
	lockWait      time.Duration
	lockOpTimeout time.Duration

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
		store:         store,
		opts:          cfg,
		ttl:           ttl,
		cookieName:    cookieName,
		path:          path,
		sameSite:      parseSameSite(cfg.SameSite),
		lockTTL:       sessionLockTTL,
		lockWait:      sessionLockWait,
		lockOpTimeout: sessionLockOpTimeout,
		locks:         make(map[string]*sessionLock),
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
		vals, ok, lerr := m.load(cookie)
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
	destroyed, invalid, dirty, fresh, id := s.state()
	if destroyed || invalid || id == "" || !dirty {
		return nil
	}
	if !fresh {
		_, ok, err := m.load(id)
		if err != nil {
			m.removeCookieHeader(gc)
			return err
		}
		if !ok {
			m.removeCookieHeader(gc)
			return nil
		}
	}
	if err := s.Save(); err != nil {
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
	if err := s.Save(); err != nil {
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

func (m *Manager) load(id string) (map[string]any, bool, error) {
	if m == nil || m.store == nil || id == "" {
		return nil, false, nil
	}
	res := cache.Fetch(context.Background(), m.store, sessionKeyPrefix+id)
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
// the backend (SET NX + owner-checked renewed lease + owner-checked release).
// The returned unlock function reports renewal loss and release failures so
// callers never silently continue after losing the cross-instance lock.
func (m *Manager) lockSession(id string) (func() error, error) {
	unlockLocal := m.lockFor(id)
	unlockDist, err := m.lockDistributed(id)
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

// sessionDistLock is one acquired distributed session lock. A heartbeat renews
// the TTL with bounded backend contexts; renewal returning false or failing
// for a full TTL marks the lock lost. unlock stops the heartbeat and reports
// loss or CompareAndDelete failures.
type sessionDistLock struct {
	store         cache.AtomicLockStore
	key           string
	token         string
	ttl           time.Duration
	renewInterval time.Duration
	opTimeout     time.Duration

	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once

	mu      sync.Mutex
	lostErr error
}

func (l *sessionDistLock) markLost(err error) {
	if err == nil {
		err = errSessionLockLost
	}
	l.mu.Lock()
	if l.lostErr == nil {
		l.lostErr = err
	}
	l.mu.Unlock()
}

func (l *sessionDistLock) lostError() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lostErr
}

func (l *sessionDistLock) heartbeat() {
	defer close(l.done)
	ticker := time.NewTicker(l.renewInterval)
	defer ticker.Stop()
	lastRenew := time.Now()
	for {
		select {
		case <-l.stop:
			return
		case <-ticker.C:
			select {
			case <-l.stop:
				return
			default:
			}
			ctx, cancel := context.WithTimeout(context.Background(), l.opTimeout)
			ok, err := l.store.CompareAndRenew(ctx, l.key, l.token, l.ttl)
			cancel()
			if err == nil {
				if ok {
					lastRenew = time.Now()
					continue
				}
				l.markLost(errSessionLockLost)
				return
			}
			if time.Since(lastRenew) >= l.ttl {
				l.markLost(fmt.Errorf("%w: renew: %v", errSessionLockLost, err))
				return
			}
		}
	}
}

func (l *sessionDistLock) unlock() error {
	l.stopOnce.Do(func() {
		close(l.stop)
		<-l.done
	})
	if err := l.lostError(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), l.opTimeout)
	defer cancel()
	ok, err := l.store.CompareAndDelete(ctx, l.key, l.token)
	if err != nil {
		return fmt.Errorf("session: unlock: %w", err)
	}
	if !ok {
		return errSessionLockLost
	}
	return nil
}

// lockDistributed acquires the cache-backed lock for id when the backend
// implements AtomicLockStore. Backends without the capability fall back to the
// local per-session mutex only. Both acquisition and the lease's renew/release
// calls use bounded contexts.
func (m *Manager) lockDistributed(id string) (func() error, error) {
	noop := func() error { return nil }
	if m == nil || m.store == nil || id == "" {
		return noop, nil
	}
	ls, ok := m.store.(cache.AtomicLockStore)
	if !ok {
		return noop, nil
	}
	token, err := crypt.Random(16)
	if err != nil {
		return nil, fmt.Errorf("session: lock token: %w", err)
	}
	key := sessionLockPrefix + id
	ttl := m.effectiveLockTTL()
	wait := m.effectiveLockWait()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	for {
		acquired, err := ls.SetNX(ctx, key, token, ttl)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return nil, errSessionLockTimeout
			}
			return nil, fmt.Errorf("session: lock: %w", err)
		}
		if acquired {
			break
		}
		if ctx.Err() != nil {
			return nil, errSessionLockTimeout
		}
		timer := time.NewTimer(sessionLockRetryPeriod)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, errSessionLockTimeout
		case <-timer.C:
		}
	}
	l := &sessionDistLock{
		store:         ls,
		key:           key,
		token:         token,
		ttl:           ttl,
		renewInterval: m.lockRenewInterval(),
		opTimeout:     m.effectiveLockOpTimeout(),
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
	}
	go l.heartbeat()
	return l.unlock, nil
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
