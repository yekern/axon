package session

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

func init() { gin.SetMode(gin.TestMode) }

func memoryCache(t *testing.T) cache.CacheInterface {
	t.Helper()
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("memory cache: %v", err)
	}
	return c
}

func redisCache(t *testing.T) (cache.CacheInterface, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, client)
	if err != nil {
		t.Fatalf("redis cache: %v", err)
	}
	return c, mr
}

func testConfig(ttl int) config.SessionConfig {
	return config.SessionConfig{
		CookieName: "axon_session",
		TTL:        ttl,
		HttpOnly:   true,
		SameSite:   "lax",
		Path:       "/",
	}
}

func newGin(w http.ResponseWriter, cookies ...*http.Cookie) *gin.Context {
	gc, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	gc.Request = req
	return gc
}

type countingSessionCache struct {
	cache.CacheInterface
	sets atomic.Int64
}

func (c *countingSessionCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	c.sets.Add(1)
	return c.CacheInterface.Set(ctx, key, value, ttl)
}

type ctxAwareLockSessionCache struct {
	*hookedSessionCache
}

func (c *ctxAwareLockSessionCache) CompareAndDelete(ctx context.Context, key, value string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return c.hookedSessionCache.CompareAndDelete(ctx, key, value)
}

type hookedSessionCache struct {
	cache.CacheInterface
	setDelay   time.Duration
	setErr     error
	setHook    func(context.Context, string, any, time.Duration) error
	deleteHook func(context.Context, string) error
	getHook    func(context.Context, string) (any, bool, error)
	lockSetNX  func(context.Context, string, string, time.Duration) (bool, error)
	lockRenew  func(context.Context, string, string, time.Duration) (bool, error)
	lockDelete func(context.Context, string, string) (bool, error)
}

func (c *hookedSessionCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if c.setHook != nil {
		return c.setHook(ctx, key, value, ttl)
	}
	if c.setErr != nil {
		return c.setErr
	}
	if c.setDelay > 0 {
		time.Sleep(c.setDelay)
	}
	return c.CacheInterface.Set(ctx, key, value, ttl)
}

func (c *hookedSessionCache) Delete(ctx context.Context, key string) error {
	if c.deleteHook != nil {
		return c.deleteHook(ctx, key)
	}
	return c.CacheInterface.Delete(ctx, key)
}

func (c *hookedSessionCache) GetWithError(ctx context.Context, key string) (any, bool, error) {
	if c.getHook != nil {
		return c.getHook(ctx, key)
	}
	return cache.GetChecked(ctx, c.CacheInterface, key)
}

func (c *hookedSessionCache) GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error) {
	return cache.GetAndDeleteChecked(ctx, c.CacheInterface, key)
}

func (c *hookedSessionCache) HasWithError(ctx context.Context, key string) (bool, error) {
	return cache.HasChecked(ctx, c.CacheInterface, key)
}

func (c *hookedSessionCache) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if c.lockSetNX != nil {
		return c.lockSetNX(ctx, key, value, ttl)
	}
	return c.CacheInterface.(cache.AtomicLockStore).SetNX(ctx, key, value, ttl)
}

func (c *hookedSessionCache) CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if c.lockRenew != nil {
		return c.lockRenew(ctx, key, value, ttl)
	}
	return c.CacheInterface.(cache.AtomicLockStore).CompareAndRenew(ctx, key, value, ttl)
}

func (c *hookedSessionCache) CompareAndDelete(ctx context.Context, key, value string) (bool, error) {
	if c.lockDelete != nil {
		return c.lockDelete(ctx, key, value)
	}
	return c.CacheInterface.(cache.AtomicLockStore).CompareAndDelete(ctx, key, value)
}

func sessionCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == "axon_session" {
			return c
		}
	}
	t.Fatal("session cookie not set")
	return nil
}

func TestLazyFromSaveAndTouch(t *testing.T) {
	counted := &countingSessionCache{CacheInterface: memoryCache(t)}
	mgr := New(counted, testConfig(60))
	rec := httptest.NewRecorder()
	gc := newGin(rec)
	s := mgr.From(gc)
	if s == nil || s.ID() == "" {
		t.Fatal("From should return an in-memory fresh session with an id")
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("From emitted cookie for untouched session: %q", got)
	}
	if err := mgr.Save(gc, s); err != nil {
		t.Fatalf("Save untouched: %v", err)
	}
	if got := counted.sets.Load(); got != 0 {
		t.Fatalf("untouched Save wrote cache %d times", got)
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("untouched Save emitted cookie: %q", got)
	}
	s.Touch()
	if err := mgr.Save(gc, s); err != nil {
		t.Fatalf("Save touched: %v", err)
	}
	if got := counted.sets.Load(); got != 1 {
		t.Fatalf("Touch Save wrote cache %d times, want 1", got)
	}
	if got := rec.Header().Get("Set-Cookie"); !strings.Contains(got, "axon_session="+s.ID()) {
		t.Fatalf("Touch Save cookie = %q", got)
	}
}

func TestUnmodifiedSaveDoesNotSlideTTL(t *testing.T) {
	c, mr := redisCache(t)
	mgr := New(c, testConfig(10))
	rec := httptest.NewRecorder()
	gc := newGin(rec)
	s := mgr.From(gc)
	s.Set("k", "v")
	if err := mgr.Save(gc, s); err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	ck := sessionCookie(t, rec)
	mr.FastForward(8 * time.Second)
	rec2 := httptest.NewRecorder()
	gc2 := newGin(rec2, ck)
	s2 := mgr.From(gc2)
	if s2.ID() != s.ID() {
		t.Fatal("session expired before TTL")
	}
	if err := mgr.Save(gc2, s2); err != nil {
		t.Fatalf("unmodified Save: %v", err)
	}
	mr.FastForward(3 * time.Second) // 11s total > 10s
	s3 := mgr.From(newGin(httptest.NewRecorder(), ck))
	if s3.ID() == s.ID() {
		t.Fatal("unmodified Save unexpectedly slid TTL")
	}
}

func TestSetGet(t *testing.T) {
	mgr := New(memoryCache(t), testConfig(60))

	rec1 := httptest.NewRecorder()
	gc1 := newGin(rec1)
	s1 := mgr.From(gc1)
	if s1 == nil || s1.ID() == "" {
		t.Fatal("From must create a session with an id")
	}
	if _, ok := s1.Get("missing"); ok {
		t.Fatal("missing key returned a value")
	}
	s1.Set("user", "alice")
	s1.Set("count", 3)
	if err := mgr.Save(gc1, s1); err != nil {
		t.Fatalf("Save: %v", err)
	}

	ck := sessionCookie(t, rec1)
	if ck.Value != s1.ID() {
		t.Fatalf("cookie value = %q, want %q", ck.Value, s1.ID())
	}
	if !ck.HttpOnly || ck.MaxAge != 60 || ck.Path != "/" || ck.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie options = %+v", ck)
	}
	if ck.Secure {
		t.Fatal("cookie Secure should default to false in test config")
	}

	// Second request with the cookie loads the persisted values.
	rec2 := httptest.NewRecorder()
	gc2 := newGin(rec2, ck)
	s2 := mgr.From(gc2)
	if s2.ID() != s1.ID() {
		t.Fatalf("session id = %q, want %q", s2.ID(), s1.ID())
	}
	if v, ok := s2.Get("user"); !ok || v != "alice" {
		t.Fatalf("user = %v, %v; want alice", v, ok)
	}
	// JSON round-trip decodes numbers as float64.
	if v, ok := s2.Get("count"); !ok || v != float64(3) {
		t.Fatalf("count = %v (%T), %v; want 3", v, v, ok)
	}

	// Multiple Sets and a Delete merge into one Save; Save without Manager.Save
	// still persists.
	s2.Set("tmp", "x")
	s2.Delete("tmp")
	s2.Set("role", "admin")
	if err := s2.Save(); err != nil {
		t.Fatalf("Session.Save: %v", err)
	}

	rec3 := httptest.NewRecorder()
	s3 := mgr.From(newGin(rec3, ck))
	if _, ok := s3.Get("tmp"); ok {
		t.Fatal("deleted key was persisted")
	}
	if v, ok := s3.Get("role"); !ok || v != "admin" {
		t.Fatalf("role = %v, %v; want admin", v, ok)
	}
}

func TestDestroy(t *testing.T) {
	mgr := New(memoryCache(t), testConfig(60))

	rec1 := httptest.NewRecorder()
	gc1 := newGin(rec1)
	s1 := mgr.From(gc1)
	s1.Set("k", "v")
	if err := mgr.Save(gc1, s1); err != nil {
		t.Fatalf("Save: %v", err)
	}
	oldCookie := sessionCookie(t, rec1)

	rec2 := httptest.NewRecorder()
	gc2 := newGin(rec2, oldCookie)
	s2 := mgr.From(gc2)
	if v, ok := s2.Get("k"); !ok || v != "v" {
		t.Fatalf("loaded k = %v, %v", v, ok)
	}
	if err := s2.Destroy(); err != nil {
		t.Fatalf("Destroy: %v", err)
	}

	// The cookie is cleared on the request that destroyed the session.
	cleared := false
	for _, h := range rec2.Header().Values("Set-Cookie") {
		if strings.Contains(h, "axon_session=") && strings.Contains(h, "Max-Age=0") {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("Destroy did not clear cookie: %v", rec2.Header().Values("Set-Cookie"))
	}

	// The old cookie no longer resolves to the destroyed session.
	rec3 := httptest.NewRecorder()
	s3 := mgr.From(newGin(rec3, oldCookie))
	if s3.ID() == s1.ID() {
		t.Fatal("destroyed session id still loadable")
	}
	if _, ok := s3.Get("k"); ok {
		t.Fatal("destroyed session data still returned")
	}

	// Saving a destroyed session must not resurrect it.
	if err := mgr.Save(gc2, s2); err != nil {
		t.Fatalf("Save after Destroy: %v", err)
	}
	rec4 := httptest.NewRecorder()
	s4 := mgr.From(newGin(rec4, oldCookie))
	if _, ok := s4.Get("k"); ok {
		t.Fatal("destroyed session was resurrected by Save")
	}
}

func TestTTL(t *testing.T) {
	c, mr := redisCache(t)
	mgr := New(c, testConfig(10))

	rec1 := httptest.NewRecorder()
	gc1 := newGin(rec1)
	s1 := mgr.From(gc1)
	s1.Set("k", "v")
	if err := mgr.Save(gc1, s1); err != nil {
		t.Fatalf("Save: %v", err)
	}
	ck := sessionCookie(t, rec1)

	// 8s later (still within the 10s TTL): an explicit Touch Save slides TTL.
	mr.FastForward(8 * time.Second)
	rec2 := httptest.NewRecorder()
	gc2 := newGin(rec2, ck)
	s2 := mgr.From(gc2)
	if s2.ID() != s1.ID() {
		t.Fatal("session expired before its TTL")
	}
	if v, ok := s2.Get("k"); !ok || v != "v" {
		t.Fatalf("k = %v, %v", v, ok)
	}
	s2.Touch()
	if err := mgr.Save(gc2, s2); err != nil {
		t.Fatalf("Save refresh: %v", err)
	}

	// Another 8s: 16s since creation > 10s TTL, but the save above refreshed it.
	mr.FastForward(8 * time.Second)
	rec3 := httptest.NewRecorder()
	s3 := mgr.From(newGin(rec3, ck))
	if s3.ID() != s1.ID() {
		t.Fatal("Save did not refresh the sliding TTL")
	}

	// Past the refreshed TTL: the session expires and a new one is created.
	mr.FastForward(11 * time.Second)
	rec4 := httptest.NewRecorder()
	s4 := mgr.From(newGin(rec4, ck))
	if s4.ID() == s1.ID() {
		t.Fatal("session did not expire after TTL")
	}
	if _, ok := s4.Get("k"); ok {
		t.Fatal("expired session still returned data")
	}
}

func TestRegenerate(t *testing.T) {
	mgr := New(memoryCache(t), testConfig(60))

	rec1 := httptest.NewRecorder()
	gc1 := newGin(rec1)
	s1 := mgr.From(gc1)
	s1.Set("user", "alice")
	if err := mgr.Save(gc1, s1); err != nil {
		t.Fatalf("Save: %v", err)
	}
	oldID := s1.ID()
	oldCookie := sessionCookie(t, rec1)

	rec2 := httptest.NewRecorder()
	gc2 := newGin(rec2, oldCookie)
	s2 := mgr.From(gc2)
	s2.Set("role", "admin")
	if err := s2.Regenerate(); err != nil {
		t.Fatalf("Regenerate: %v", err)
	}
	newID := s2.ID()
	if newID == "" || newID == oldID {
		t.Fatalf("new id = %q, old = %q", newID, oldID)
	}
	if v, ok := s2.Get("user"); !ok || v != "alice" {
		t.Fatalf("user after regenerate = %v, %v", v, ok)
	}
	if v, ok := s2.Get("role"); !ok || v != "admin" {
		t.Fatalf("role after regenerate = %v, %v", v, ok)
	}

	// The cookie is rotated to the new ID.
	var newCookie *http.Cookie
	for _, c := range rec2.Result().Cookies() {
		if c.Name == "axon_session" {
			newCookie = c
		}
	}
	if newCookie == nil || newCookie.Value != newID {
		t.Fatalf("rotated cookie = %+v, want value %q", newCookie, newID)
	}

	// Old ID is gone: the old cookie starts a fresh session.
	recOld := httptest.NewRecorder()
	sOld := mgr.From(newGin(recOld, oldCookie))
	if sOld.ID() == oldID {
		t.Fatal("old session id is still loadable")
	}
	if _, ok := sOld.Get("user"); ok {
		t.Fatal("old session still exposes data")
	}

	// Data (including the pending Set) is preserved under the new ID.
	rec3 := httptest.NewRecorder()
	s3 := mgr.From(newGin(rec3, newCookie))
	if s3.ID() != newID {
		t.Fatalf("reload id = %q, want %q", s3.ID(), newID)
	}
	if v, ok := s3.Get("user"); !ok || v != "alice" {
		t.Fatalf("reloaded user = %v, %v", v, ok)
	}
	if v, ok := s3.Get("role"); !ok || v != "admin" {
		t.Fatalf("reloaded role = %v, %v", v, ok)
	}
}

func TestConcurrent(t *testing.T) {
	mgr := New(memoryCache(t), testConfig(60))

	rec0 := httptest.NewRecorder()
	gc0 := newGin(rec0)
	s0 := mgr.From(gc0)
	s0.Set("base", "1")
	if err := mgr.Save(gc0, s0); err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	ck := sessionCookie(t, rec0)

	const n = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			gc := newGin(rec, ck)
			s := mgr.From(gc)
			if s.ID() != ck.Value {
				errs <- fmt.Errorf("goroutine %d loaded id %q", i, s.ID())
				return
			}
			s.Set(fmt.Sprintf("k%02d", i), i)
			<-start
			if err := mgr.Save(gc, s); err != nil {
				errs <- fmt.Errorf("goroutine %d save: %w", i, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	s := mgr.From(newGin(rec, ck))
	if v, ok := s.Get("base"); !ok || v != "1" {
		t.Fatalf("base = %v, %v", v, ok)
	}
	for i := 0; i < n; i++ {
		key := fmt.Sprintf("k%02d", i)
		v, ok := s.Get(key)
		if !ok || v != float64(i) {
			t.Fatalf("lost concurrent write %s = %v (%T), %v", key, v, v, ok)
		}
	}
}

func TestInvalidatedSave(t *testing.T) {
	mgr := New(memoryCache(t), testConfig(60))

	// Seed a session.
	rec0 := httptest.NewRecorder()
	gc0 := newGin(rec0)
	s0 := mgr.From(gc0)
	s0.Set("a", "1")
	if err := mgr.Save(gc0, s0); err != nil {
		t.Fatalf("seed save: %v", err)
	}
	ck := sessionCookie(t, rec0)
	oldID := s0.ID()

	// Request B loads the session and records a pending change.
	recB := httptest.NewRecorder()
	gcB := newGin(recB, ck)
	sB := mgr.From(gcB)
	sB.Set("b", "2")

	// Request A regenerates the session (old ID deleted, new ID written).
	recA := httptest.NewRecorder()
	sA := mgr.From(newGin(recA, ck))
	if err := sA.Regenerate(); err != nil {
		t.Fatalf("Regenerate: %v", err)
	}

	// B's stale Save must not resurrect the pre-rotation ID.
	if err := mgr.Save(gcB, sB); err != nil {
		t.Fatalf("stale save: %v", err)
	}
	if _, ok, _ := mgr.load(oldID); ok {
		t.Fatal("stale Save resurrected the pre-rotation session ID")
	}
	// B must not emit a deletion cookie that could clobber the rotated one.
	for _, h := range recB.Header().Values("Set-Cookie") {
		if strings.Contains(h, "axon_session=") {
			t.Fatalf("stale Save emitted a session cookie: %v", recB.Header().Values("Set-Cookie"))
		}
	}

	// Same guarantee after Destroy: an in-flight Save with pending changes
	// must not bring the destroyed ID back.
	rec1 := httptest.NewRecorder()
	gc1 := newGin(rec1)
	s1 := mgr.From(gc1)
	s1.Set("x", "1")
	if err := mgr.Save(gc1, s1); err != nil {
		t.Fatalf("save2: %v", err)
	}
	ck2 := sessionCookie(t, rec1)
	id2 := s1.ID()

	recStale := httptest.NewRecorder()
	sStale := mgr.From(newGin(recStale, ck2))
	sStale.Set("y", "2")

	sKill := mgr.From(newGin(httptest.NewRecorder(), ck2))
	if err := sKill.Destroy(); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if err := sStale.Save(); err != nil {
		t.Fatalf("stale save after destroy: %v", err)
	}
	if _, ok, _ := mgr.load(id2); ok {
		t.Fatal("stale Save resurrected a destroyed session ID")
	}

	// A stale Regenerate after another request destroyed the session must fail
	// (and clear its cookie) instead of minting a new ID from stale data.
	rec3 := httptest.NewRecorder()
	gc3 := newGin(rec3)
	s3 := mgr.From(gc3)
	s3.Set("v", "1")
	if err := mgr.Save(gc3, s3); err != nil {
		t.Fatalf("save3: %v", err)
	}
	ck3 := sessionCookie(t, rec3)
	recStaleR := httptest.NewRecorder()
	sStaleR := mgr.From(newGin(recStaleR, ck3))
	if err := mgr.From(newGin(httptest.NewRecorder(), ck3)).Destroy(); err != nil {
		t.Fatalf("Destroy3: %v", err)
	}
	if err := sStaleR.Regenerate(); err == nil {
		t.Fatal("Regenerate on an invalidated session should fail")
	}
	for _, h := range recStaleR.Header().Values("Set-Cookie") {
		if strings.Contains(h, "axon_session=") {
			t.Fatalf("invalidated Regenerate emitted a session cookie: %v", recStaleR.Header().Values("Set-Cookie"))
		}
	}
}

func TestConcurrentSharedRedis(t *testing.T) {
	c, _ := redisCache(t)
	cfg := testConfig(60)
	mgrA := New(c, cfg)
	mgrB := New(c, cfg)

	rec0 := httptest.NewRecorder()
	gc0 := newGin(rec0)
	s0 := mgrA.From(gc0)
	s0.Set("base", "1")
	if err := mgrA.Save(gc0, s0); err != nil {
		t.Fatalf("seed save: %v", err)
	}
	ck := sessionCookie(t, rec0)

	// Half of the concurrent writers go through each manager instance (two
	// local lock registries sharing the same redis cache), exercising the
	// cache-backed distributed session lock.
	const n = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			mgr := mgrA
			if i%2 == 1 {
				mgr = mgrB
			}
			rec := httptest.NewRecorder()
			gc := newGin(rec, ck)
			s := mgr.From(gc)
			if s.ID() != ck.Value {
				errs <- fmt.Errorf("goroutine %d loaded id %q", i, s.ID())
				return
			}
			s.Set(fmt.Sprintf("k%02d", i), i)
			<-start
			if err := mgr.Save(gc, s); err != nil {
				errs <- fmt.Errorf("goroutine %d save: %w", i, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	s := mgrB.From(newGin(rec, ck))
	if v, ok := s.Get("base"); !ok || v != "1" {
		t.Fatalf("base = %v, %v", v, ok)
	}
	for i := 0; i < n; i++ {
		key := fmt.Sprintf("k%02d", i)
		v, ok := s.Get(key)
		if !ok || v != float64(i) {
			t.Fatalf("lost cross-instance write %s = %v (%T), %v", key, v, v, ok)
		}
	}
}

func TestSharedRedis(t *testing.T) {
	c, _ := redisCache(t)
	cfg := testConfig(60)
	mgrA := New(c, cfg)
	mgrB := New(c, cfg)

	recA := httptest.NewRecorder()
	gcA := newGin(recA)
	sA := mgrA.From(gcA)
	sA.Set("user", "alice")
	if err := mgrA.Save(gcA, sA); err != nil {
		t.Fatalf("mgrA save: %v", err)
	}
	ck := sessionCookie(t, recA)

	// A second manager instance sharing the same redis cache sees the session.
	recB := httptest.NewRecorder()
	gcB := newGin(recB, ck)
	sB := mgrB.From(gcB)
	if sB.ID() != sA.ID() {
		t.Fatalf("mgrB id = %q, want %q", sB.ID(), sA.ID())
	}
	if v, ok := sB.Get("user"); !ok || v != "alice" {
		t.Fatalf("mgrB user = %v, %v", v, ok)
	}
	sB.Set("role", "admin")
	if err := mgrB.Save(gcB, sB); err != nil {
		t.Fatalf("mgrB save: %v", err)
	}

	// mgrA sees mgrB's update.
	recA2 := httptest.NewRecorder()
	sA2 := mgrA.From(newGin(recA2, ck))
	if v, ok := sA2.Get("role"); !ok || v != "admin" {
		t.Fatalf("mgrA role = %v, %v", v, ok)
	}
}

func TestSessionLockTimingDefaultsAligned(t *testing.T) {
	mgr := New(memoryCache(t), testConfig(60))
	if mgr.lockTTL <= 0 || mgr.lockWait <= 0 || mgr.lockWait > mgr.lockTTL {
		t.Fatalf("lock timing misaligned: ttl=%v wait=%v", mgr.lockTTL, mgr.lockWait)
	}
	if renew := mgr.lockRenewInterval(); renew <= 0 || renew >= mgr.lockTTL {
		t.Fatalf("renew interval = %v, want within (0, ttl=%v)", renew, mgr.lockTTL)
	}
}

func TestSessionLockTimeoutIsBounded(t *testing.T) {
	base := memoryCache(t)
	store := &hookedSessionCache{
		CacheInterface: base,
		lockSetNX: func(ctx context.Context, _, _ string, _ time.Duration) (bool, error) {
			<-ctx.Done()
			return false, ctx.Err()
		},
	}
	mgr := New(store, testConfig(60))
	mgr.lockWait = 80 * time.Millisecond
	mgr.lockOpTimeout = 50 * time.Millisecond
	rec := httptest.NewRecorder()
	gc := newGin(rec)
	s := mgr.From(gc)
	s.Set("k", "v")
	start := time.Now()
	err := mgr.Save(gc, s)
	if err == nil || !strings.Contains(err.Error(), "lock timeout") {
		t.Fatalf("Save error = %v, want lock timeout", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("lock acquisition blocked for %v, want bounded", elapsed)
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("failed locked Save emitted cookie: %q", got)
	}
}

func TestSessionLockRenewKeepsLeaseAlive(t *testing.T) {
	base := memoryCache(t)
	var renewals atomic.Int32
	store := &hookedSessionCache{
		CacheInterface: base,
		setDelay:       150 * time.Millisecond,
		lockRenew: func(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
			renewals.Add(1)
			return base.(cache.AtomicLockStore).CompareAndRenew(ctx, key, value, ttl)
		},
	}
	mgr := New(store, testConfig(60))
	mgr.lockTTL = 90 * time.Millisecond
	mgr.lockOpTimeout = 50 * time.Millisecond
	mgr.lockWait = 100 * time.Millisecond
	rec := httptest.NewRecorder()
	gc := newGin(rec)
	s := mgr.From(gc)
	s.Set("k", "v")
	if err := mgr.Save(gc, s); err != nil {
		t.Fatalf("Save with slow store: %v", err)
	}
	if renewals.Load() == 0 {
		t.Fatal("session lock heartbeat did not renew during slow Save")
	}
	if got := rec.Header().Get("Set-Cookie"); !strings.Contains(got, "axon_session=") {
		t.Fatalf("successful Save cookie = %q", got)
	}
}

func TestSessionLockLostDuringRenewFailsSave(t *testing.T) {
	base := memoryCache(t)
	var deletes atomic.Int32
	store := &hookedSessionCache{
		CacheInterface: base,
		setDelay:       120 * time.Millisecond,
		lockRenew: func(context.Context, string, string, time.Duration) (bool, error) {
			return false, nil
		},
		lockDelete: func(context.Context, string, string) (bool, error) {
			deletes.Add(1)
			return false, nil
		},
	}
	mgr := New(store, testConfig(60))
	mgr.lockTTL = 90 * time.Millisecond
	mgr.lockOpTimeout = 50 * time.Millisecond
	mgr.lockWait = 100 * time.Millisecond
	rec := httptest.NewRecorder()
	gc := newGin(rec)
	s := mgr.From(gc)
	s.Set("k", "v")
	err := mgr.Save(gc, s)
	if err == nil || !strings.Contains(err.Error(), "lock lost") {
		t.Fatalf("Save error = %v, want lock lost", err)
	}
	if got := deletes.Load(); got != 0 {
		t.Fatalf("lost lock attempted %d backend deletes, want 0", got)
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("lost-lock Save emitted cookie: %q", got)
	}
	destroyed, invalid, dirty, _, _ := s.state()
	if destroyed || invalid || !dirty {
		t.Fatalf("lost-lock Save cleared session state: destroyed=%v invalid=%v dirty=%v", destroyed, invalid, dirty)
	}
	if v, ok := s.Get("k"); !ok || v != "v" {
		t.Fatalf("lost-lock Save dropped pending value: %v, %v", v, ok)
	}
}

func TestSessionLockRenewErrorReachingTTLFailsSave(t *testing.T) {
	base := memoryCache(t)
	store := &hookedSessionCache{
		CacheInterface: base,
		setDelay:       250 * time.Millisecond,
		lockRenew: func(ctx context.Context, _, _ string, _ time.Duration) (bool, error) {
			<-ctx.Done()
			return false, errors.New("renew backend down")
		},
	}
	mgr := New(store, testConfig(60))
	mgr.lockTTL = 120 * time.Millisecond
	mgr.lockOpTimeout = 50 * time.Millisecond
	mgr.lockWait = 100 * time.Millisecond
	rec := httptest.NewRecorder()
	gc := newGin(rec)
	s := mgr.From(gc)
	s.Set("k", "v")
	err := mgr.Save(gc, s)
	if err == nil || !strings.Contains(err.Error(), "lock lost") {
		t.Fatalf("Save error = %v, want lock lost after renew failures", err)
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("Save after renew TTL failure emitted cookie: %q", got)
	}
}

func TestFromWithErrorStoreFailureDoesNotFabricateSession(t *testing.T) {
	base := memoryCache(t)
	cfg := testConfig(60)
	seedMgr := New(&hookedSessionCache{CacheInterface: base}, cfg)
	rec0 := httptest.NewRecorder()
	gc0 := newGin(rec0)
	s0 := seedMgr.From(gc0)
	s0.Set("user", "alice")
	if err := seedMgr.Save(gc0, s0); err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	ck := sessionCookie(t, rec0)

	readErr := errors.New("redis unavailable")
	mgr := New(&hookedSessionCache{
		CacheInterface: base,
		getHook: func(context.Context, string) (any, bool, error) {
			return nil, false, readErr
		},
	}, cfg)

	rec := httptest.NewRecorder()
	gc := newGin(rec, ck)
	s, err := mgr.FromWithError(gc)
	if s != nil || !errors.Is(err, readErr) {
		t.Fatalf("FromWithError = %v, %v; want nil + read error", s, err)
	}
	if got := mgr.From(gc); got != nil {
		t.Fatal("From fabricated a session on backend read failure")
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("backend read failure emitted cookie: %q", got)
	}
	// The existing stored session must remain intact and loadable later.
	healthy := New(base, cfg)
	s2 := healthy.From(newGin(httptest.NewRecorder(), ck))
	if s2 == nil || s2.ID() != s0.ID() {
		t.Fatalf("stored session lost after read failure: %+v", s2)
	}
	if v, ok := s2.Get("user"); !ok || v != "alice" {
		t.Fatalf("stored user = %v, %v", v, ok)
	}
}

func TestSaveReloadFailureKeepsPendingAndEmitsNoCookie(t *testing.T) {
	base := memoryCache(t)
	var failReads atomic.Bool
	store := &hookedSessionCache{
		CacheInterface: base,
		getHook: func(ctx context.Context, key string) (any, bool, error) {
			if failReads.Load() {
				return nil, false, errors.New("cache down")
			}
			return cache.GetChecked(ctx, base, key)
		},
	}
	cfg := testConfig(60)
	mgr := New(store, cfg)
	rec0 := httptest.NewRecorder()
	gc0 := newGin(rec0)
	s0 := mgr.From(gc0)
	s0.Set("base", "1")
	if err := mgr.Save(gc0, s0); err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	ck := sessionCookie(t, rec0)

	rec := httptest.NewRecorder()
	gc := newGin(rec, ck)
	s := mgr.From(gc)
	if s == nil {
		t.Fatal("load failed unexpectedly")
	}
	s.Set("extra", "2")
	failReads.Store(true)
	if err := mgr.Save(gc, s); err == nil {
		t.Fatal("Save should fail when reload reads fail")
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("failed Save emitted cookie before persistence: %q", got)
	}
	destroyed, invalid, dirty, fresh, _ := s.state()
	if destroyed || invalid || !dirty || fresh {
		t.Fatalf("failed Save mutated session state: destroyed=%v invalid=%v dirty=%v fresh=%v", destroyed, invalid, dirty, fresh)
	}

	failReads.Store(false)
	if err := mgr.Save(gc, s); err != nil {
		t.Fatalf("retry Save after recovery: %v", err)
	}
	if got := rec.Header().Get("Set-Cookie"); !strings.Contains(got, "axon_session=") {
		t.Fatalf("successful Save cookie = %q", got)
	}
	healthy := New(base, cfg)
	s2 := healthy.From(newGin(httptest.NewRecorder(), ck))
	if v, ok := s2.Get("base"); !ok || v != "1" {
		t.Fatalf("base = %v, %v", v, ok)
	}
	if v, ok := s2.Get("extra"); !ok || v != "2" {
		t.Fatalf("pending delta lost across read failure: extra=%v, %v", v, ok)
	}
}

func TestSaveAfterSuccessfulStoreIgnoresLateCancellation(t *testing.T) {
	base := memoryCache(t)
	cfg := testConfig(60)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &hookedSessionCache{CacheInterface: base}
	store.setHook = func(ctx context.Context, key string, value any, ttl time.Duration) error {
		if err := base.Set(ctx, key, value, ttl); err != nil {
			return err
		}
		cancel()
		return nil
	}
	mgr := New(store, cfg)
	rec := httptest.NewRecorder()
	gc, _ := gin.CreateTestContext(rec)
	gc.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	s := mgr.From(gc)
	s.Set("k", "v")
	if err := mgr.Save(gc, s); err != nil {
		t.Fatalf("Save = %v, want success after persisted write", err)
	}
	if _, _, dirty, _, _ := s.state(); dirty {
		t.Fatal("saved session remained dirty")
	}
	ck := sessionCookie(t, rec)
	healthy := New(base, cfg)
	loaded := healthy.From(newGin(httptest.NewRecorder(), ck))
	if got, ok := loaded.Get("k"); !ok || got != "v" {
		t.Fatalf("persisted value = %v, %v; want v, true", got, ok)
	}
}

func TestSyncCookieReadErrorKeepsPendingAndEmitsNoCookie(t *testing.T) {
	base := memoryCache(t)
	var failReads atomic.Bool
	store := &hookedSessionCache{
		CacheInterface: base,
		getHook: func(ctx context.Context, key string) (any, bool, error) {
			if failReads.Load() {
				return nil, false, errors.New("cache down")
			}
			return cache.GetChecked(ctx, base, key)
		},
	}
	mgr := New(store, testConfig(60))
	rec0 := httptest.NewRecorder()
	gc0 := newGin(rec0)
	s0 := mgr.From(gc0)
	s0.Set("base", "1")
	if err := mgr.Save(gc0, s0); err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	ck := sessionCookie(t, rec0)

	rec := httptest.NewRecorder()
	gc := newGin(rec, ck)
	s := mgr.From(gc)
	s.Set("extra", "2")
	failReads.Store(true)
	if err := mgr.SyncCookie(gc, s); err == nil {
		t.Fatal("SyncCookie should fail when error-aware reload fails")
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("SyncCookie failure emitted cookie: %q", got)
	}
	destroyed, invalid, dirty, _, _ := s.state()
	if destroyed || invalid || !dirty {
		t.Fatalf("SyncCookie failure mutated state: destroyed=%v invalid=%v dirty=%v", destroyed, invalid, dirty)
	}
	failReads.Store(false)
	if err := mgr.SyncCookie(gc, s); err != nil {
		t.Fatalf("SyncCookie retry: %v", err)
	}
	if got := rec.Header().Get("Set-Cookie"); !strings.Contains(got, "axon_session=") {
		t.Fatalf("SyncCookie retry cookie = %q", got)
	}
}

func TestSessionCacheOperationsHonorContext(t *testing.T) {
	cfg := testConfig(60)
	base := memoryCache(t)
	seedMgr := New(base, cfg)
	rec0 := httptest.NewRecorder()
	gc0 := newGin(rec0)
	s0 := seedMgr.From(gc0)
	s0.Set("user", "alice")
	if err := seedMgr.Save(gc0, s0); err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	ck := sessionCookie(t, rec0)

	t.Run("read_cancel", func(t *testing.T) {
		store := &hookedSessionCache{
			CacheInterface: base,
			getHook: func(ctx context.Context, _ string) (any, bool, error) {
				<-ctx.Done()
				return nil, false, ctx.Err()
			},
		}
		mgr := New(store, cfg)
		mgr.cacheOpTimeout = time.Second
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		rec := httptest.NewRecorder()
		gc, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
		req.AddCookie(ck)
		gc.Request = req
		start := time.Now()
		s, err := mgr.FromWithError(gc)
		if s != nil || err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("FromWithError = %v, %v; want nil + deadline error", s, err)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("request cancellation did not stop read wait: %v", elapsed)
		}
		if got := rec.Header().Get("Set-Cookie"); got != "" {
			t.Fatalf("canceled read emitted cookie: %q", got)
		}
	})

	t.Run("store_cancel", func(t *testing.T) {
		hook := &hookedSessionCache{
			CacheInterface: base,
			setHook: func(ctx context.Context, _ string, _ any, _ time.Duration) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		mgr := New(&ctxAwareLockSessionCache{hookedSessionCache: hook}, cfg)
		mgr.cacheOpTimeout = time.Second
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		rec := httptest.NewRecorder()
		gc, _ := gin.CreateTestContext(rec)
		gc.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
		s := mgr.From(gc)
		s.Set("k", "v")
		start := time.Now()
		err := mgr.Save(gc, s)
		if err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Save error = %v, want deadline exceeded", err)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("request cancellation did not stop store wait: %v", elapsed)
		}
		if base.Has(context.Background(), sessionLockPrefix+s.ID()) {
			t.Fatal("canceled Save leaked distributed session lock")
		}
		_, _, dirty, _, _ := s.state()
		if !dirty {
			t.Fatal("failed save dropped pending session state")
		}
		if got := rec.Header().Get("Set-Cookie"); got != "" {
			t.Fatalf("failed store emitted cookie: %q", got)
		}
	})

	t.Run("internal_store_timeout", func(t *testing.T) {
		store := &hookedSessionCache{
			CacheInterface: base,
			setHook: func(ctx context.Context, _ string, _ any, _ time.Duration) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		mgr := New(store, cfg)
		mgr.cacheOpTimeout = 30 * time.Millisecond
		rec := httptest.NewRecorder()
		gc := newGin(rec)
		s := mgr.From(gc)
		s.Set("k", "v")
		start := time.Now()
		err := mgr.Save(gc, s)
		if err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Save error = %v, want deadline exceeded", err)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("internal cache timeout not bounded: %v", elapsed)
		}
	})

	t.Run("delete_cancel", func(t *testing.T) {
		store := &hookedSessionCache{
			CacheInterface: base,
			deleteHook: func(ctx context.Context, _ string) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		mgr := New(store, cfg)
		mgr.cacheOpTimeout = time.Second
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		rec := httptest.NewRecorder()
		gc, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
		req.AddCookie(ck)
		gc.Request = req
		s, err := mgr.FromWithError(gc)
		if err != nil {
			t.Fatalf("load for delete test: %v", err)
		}
		start := time.Now()
		if err := s.Destroy(); err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Destroy error = %v, want deadline exceeded", err)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("request cancellation did not stop delete wait: %v", elapsed)
		}
		if got := rec.Header().Get("Set-Cookie"); got != "" {
			t.Fatalf("failed delete emitted cookie: %q", got)
		}
	})
}

func TestSessionLockAcquireHonorsRequestCancellation(t *testing.T) {
	base := memoryCache(t)
	store := &hookedSessionCache{
		CacheInterface: base,
		lockSetNX: func(ctx context.Context, _, _ string, _ time.Duration) (bool, error) {
			<-ctx.Done()
			return false, ctx.Err()
		},
	}
	mgr := New(store, testConfig(60))
	mgr.lockWait = 5 * time.Second
	mgr.lockOpTimeout = 50 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	rec := httptest.NewRecorder()
	gc, _ := gin.CreateTestContext(rec)
	gc.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	s := mgr.From(gc)
	s.Set("k", "v")
	start := time.Now()
	err := mgr.Save(gc, s)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Save error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("lock wait ignored request cancellation: %v", elapsed)
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("failed lock emitted cookie: %q", got)
	}
}

func TestSessionLocalLockHonorsContext(t *testing.T) {
	mgr := New(memoryCache(t), testConfig(60))
	unlock, err := mgr.lockForContext(context.Background(), "same-id")
	if err != nil {
		t.Fatalf("initial local lock: %v", err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := mgr.lockForContext(ctx, "same-id"); err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lockForContext error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("local lock wait ignored context: %v", elapsed)
	}
}

func TestSessionUnlockErrorFailsSave(t *testing.T) {
	base := memoryCache(t)
	sentinel := errors.New("release backend down")
	store := &hookedSessionCache{
		CacheInterface: base,
		lockDelete: func(context.Context, string, string) (bool, error) {
			return false, sentinel
		},
	}
	mgr := New(store, testConfig(60))
	rec := httptest.NewRecorder()
	gc := newGin(rec)
	s := mgr.From(gc)
	s.Set("k", "v")
	err := mgr.Save(gc, s)
	if err == nil || !errors.Is(err, sentinel) {
		t.Fatalf("Save error = %v, want unlock error wrapping sentinel", err)
	}
	if !strings.Contains(err.Error(), "unlock") {
		t.Fatalf("Save error = %v, want unlock context", err)
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("Save with unlock error emitted cookie: %q", got)
	}
}
func TestSessionLockLostContextAwareStoreDoesNotCommit(t *testing.T) {
	base := memoryCache(t)
	store := &hookedSessionCache{
		CacheInterface: base,
		setHook: func(ctx context.Context, _ string, _ any, _ time.Duration) error {
			<-ctx.Done()
			return ctx.Err()
		},
		lockRenew: func(context.Context, string, string, time.Duration) (bool, error) {
			return false, nil
		},
	}
	mgr := New(store, testConfig(60))
	mgr.lockTTL = 90 * time.Millisecond
	mgr.lockOpTimeout = 50 * time.Millisecond
	mgr.lockWait = 100 * time.Millisecond
	rec := httptest.NewRecorder()
	gc := newGin(rec)
	s := mgr.From(gc)
	s.Set("k", "v")
	err := mgr.Save(gc, s)
	if err == nil || !strings.Contains(err.Error(), "lock lost") {
		t.Fatalf("Save error = %v, want lock lost", err)
	}
	if base.Has(context.Background(), sessionKeyPrefix+s.ID()) {
		t.Fatal("context-aware store committed after lock loss")
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("lost-lock Save emitted cookie: %q", got)
	}
	destroyed, invalid, dirty, _, _ := s.state()
	if destroyed || invalid || !dirty {
		t.Fatalf("lost-lock Save mutated state: destroyed=%v invalid=%v dirty=%v", destroyed, invalid, dirty)
	}
	if v, ok := s.Get("k"); !ok || v != "v" {
		t.Fatalf("lost-lock Save dropped pending value: %v, %v", v, ok)
	}
}

func TestSessionLockLostDuringDestroyLeavesStateAndCookie(t *testing.T) {
	base := memoryCache(t)
	cfg := testConfig(60)
	seedMgr := New(&hookedSessionCache{CacheInterface: base}, cfg)
	rec0 := httptest.NewRecorder()
	gc0 := newGin(rec0)
	s0 := seedMgr.From(gc0)
	s0.Set("user", "alice")
	if err := seedMgr.Save(gc0, s0); err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	ck := sessionCookie(t, rec0)
	id := s0.ID()

	store := &hookedSessionCache{
		CacheInterface: base,
		deleteHook: func(ctx context.Context, _ string) error {
			<-ctx.Done()
			return ctx.Err()
		},
		lockRenew: func(context.Context, string, string, time.Duration) (bool, error) {
			return false, nil
		},
	}
	mgr := New(store, cfg)
	mgr.lockTTL = 90 * time.Millisecond
	mgr.lockOpTimeout = 50 * time.Millisecond
	mgr.lockWait = 100 * time.Millisecond
	rec := httptest.NewRecorder()
	gc := newGin(rec, ck)
	s := mgr.From(gc)
	if s == nil || s.ID() != id {
		t.Fatalf("loaded session = %+v, want id %s", s, id)
	}
	err := s.Destroy()
	if err == nil || !strings.Contains(err.Error(), "lock lost") {
		t.Fatalf("Destroy error = %v, want lock lost", err)
	}
	if s.isDestroyed() {
		t.Fatal("lost-lock Destroy marked session destroyed")
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("lost-lock Destroy cleared cookie: %q", got)
	}
	if !base.Has(context.Background(), sessionKeyPrefix+id) {
		t.Fatal("lost-lock Destroy deleted session store entry")
	}
	if v, ok := s.Get("user"); !ok || v != "alice" {
		t.Fatalf("lost-lock Destroy dropped session values: %v, %v", v, ok)
	}
}

func TestSessionLockLostDuringRegenerateLeavesIDAndPending(t *testing.T) {
	base := memoryCache(t)
	cfg := testConfig(60)
	seedMgr := New(&hookedSessionCache{CacheInterface: base}, cfg)
	rec0 := httptest.NewRecorder()
	gc0 := newGin(rec0)
	s0 := seedMgr.From(gc0)
	s0.Set("user", "alice")
	if err := seedMgr.Save(gc0, s0); err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	ck := sessionCookie(t, rec0)
	oldID := s0.ID()

	store := &hookedSessionCache{
		CacheInterface: base,
		setHook: func(ctx context.Context, _ string, _ any, _ time.Duration) error {
			<-ctx.Done()
			return ctx.Err()
		},
		lockRenew: func(context.Context, string, string, time.Duration) (bool, error) {
			return false, nil
		},
	}
	mgr := New(store, cfg)
	mgr.lockTTL = 90 * time.Millisecond
	mgr.lockOpTimeout = 50 * time.Millisecond
	mgr.lockWait = 100 * time.Millisecond
	rec := httptest.NewRecorder()
	gc := newGin(rec, ck)
	s := mgr.From(gc)
	if s == nil || s.ID() != oldID {
		t.Fatalf("loaded session = %+v, want id %s", s, oldID)
	}
	s.Set("new", "value")
	err := s.Regenerate()
	if err == nil || !strings.Contains(err.Error(), "lock lost") {
		t.Fatalf("Regenerate error = %v, want lock lost", err)
	}
	if s.ID() != oldID {
		t.Fatalf("lost-lock Regenerate changed id to %q, want %q", s.ID(), oldID)
	}
	destroyed, invalid, dirty, _, _ := s.state()
	if destroyed || invalid || !dirty {
		t.Fatalf("lost-lock Regenerate mutated state: destroyed=%v invalid=%v dirty=%v", destroyed, invalid, dirty)
	}
	if v, ok := s.Get("new"); !ok || v != "value" {
		t.Fatalf("lost-lock Regenerate dropped pending value: %v, %v", v, ok)
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("lost-lock Regenerate emitted cookie: %q", got)
	}
	if !base.Has(context.Background(), sessionKeyPrefix+oldID) {
		t.Fatal("lost-lock Regenerate deleted old session entry")
	}
}
