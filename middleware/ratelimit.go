package middleware

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"net"
	nethttp "net/http"
	"strconv"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	axhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/router"
)

// RateLimiter enforces a fixed-window rate limit. It is reusable: Middleware
// installs it in a chain, while Check can be called from another middleware
// (e.g. an auth failure path) without propagating to the next handler. All
// checks share one backend/counter, so a user/ip+user limiter can limit
// authenticated requests by user and auth failures by the same IP fallback.
type RateLimiter struct {
	cfg config.RateLimitConfig
	l   limiter
}

// NewRateLimiter builds a limiter for cfg (memory/redis; redis uses an atomic
// Lua script). A disabled config yields a no-op limiter.
func NewRateLimiter(cfg config.RateLimitConfig, client *goredis.Client) (*RateLimiter, error) {
	if !cfg.Enabled {
		return &RateLimiter{cfg: cfg}, nil
	}
	l, err := newLimiter(cfg, client)
	if err != nil {
		return nil, fmt.Errorf("middleware: rate limit: %w", err)
	}
	return &RateLimiter{cfg: cfg, l: l}, nil
}

// RateLimit returns fixed-window rate-limit middleware (memory/redis; redis
// uses an atomic Lua script). The key dimension is cfg.KeyBy (ip|user|ip+user);
// exceeding the limit responds 429 with Retry-After (middleware.md §3). Backend
// errors fail closed with 503 so a store outage cannot disable protection.
func RateLimit(cfg config.RateLimitConfig, client *goredis.Client) (router.MiddlewareFunc, error) {
	rl, err := NewRateLimiter(cfg, client)
	if err != nil {
		return nil, err
	}
	return rl.Middleware(), nil
}

// Middleware returns a router middleware that checks the limit and calls
// Next when allowed.
func (rl *RateLimiter) Middleware() router.MiddlewareFunc {
	return func(c *router.Context) {
		if !rl.Check(c) {
			return
		}
		c.Next()
	}
}

// Check consults the limiter for the request identity/IP and writes a 429
// response (with Retry-After) when the bucket is exhausted. It reports false
// only when the response was already written and the caller must stop. Backend
// errors fail closed with 503.
func (rl *RateLimiter) Check(c *router.Context) bool {
	if rl == nil || rl.l == nil || c == nil {
		return true
	}
	id := c.Identity()
	var guard, tenant, user string
	if id != nil {
		guard, tenant, user = id.Guard, id.TenantID, id.UserID
	}
	key := rateLimitKeyFor(rl.cfg, rl.clientIP(c), user, guard, tenant)
	return rl.checkKey(c, key)
}

// CheckFallback consults the anonymous IP bucket used when a pre-auth request is
// rejected (CSRF/413/401/403) before the post-auth user limiter runs. It never
// includes identity fields, so a protected rejection cannot pollute a user
// bucket and a later authenticated request is not double-counted.
func (rl *RateLimiter) CheckFallback(c *router.Context) bool {
	if rl == nil || rl.l == nil || c == nil {
		return true
	}
	return rl.checkKey(c, "ip:"+rl.clientIP(c))
}

func (rl *RateLimiter) checkKey(c *router.Context, key string) bool {
	allowed, retryAfter, err := rl.l.allow(c.Request.Context(), key)
	if err != nil {
		logger.WithContext(c.Request.Context()).Warn("rate limit backend error", zap.Error(err))
		e := *axhttp.ErrInternal
		e.HTTP = nethttp.StatusServiceUnavailable
		e.Message = "rate limit unavailable"
		e.Err = err
		c.Fail(&e)
		c.Abort()
		return false
	}
	if !allowed {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
		c.Fail(axhttp.ErrRateLimit)
		c.Abort()
		return false
	}
	return true
}

// clientIP resolves the client address subject to the configured proxy policy.
// Gin's ClientIP only honors forwarded headers from configured trusted proxies
// and walks X-Forwarded-For right-to-left, so clients cannot spoof buckets.
func (rl *RateLimiter) clientIP(c *router.Context) string {
	ip := remoteHost(c.Request.RemoteAddr)
	if rl.cfg.TrustProxy {
		ip = c.ClientIP()
	}
	return ip
}

// limiter is the backend abstraction for a fixed-window counter.
type limiter interface {
	allow(ctx context.Context, key string) (allowed bool, retryAfter int, err error)
}

func newLimiter(cfg config.RateLimitConfig, client *goredis.Client) (limiter, error) {
	window, err := time.ParseDuration(cfg.Window)
	if err != nil || window <= 0 {
		return nil, fmt.Errorf("invalid window %q", cfg.Window)
	}
	if cfg.Requests <= 0 {
		return nil, fmt.Errorf("requests must be positive")
	}
	switch cfg.Driver {
	case "", "memory":
		return &memoryLimiter{requests: cfg.Requests, window: window, hits: make(map[string]*hit)}, nil
	case "redis":
		if client == nil {
			return nil, fmt.Errorf("redis driver requires a redis client")
		}
		return &redisLimiter{client: client, requests: cfg.Requests, window: window}, nil
	default:
		return nil, fmt.Errorf("unsupported driver %q", cfg.Driver)
	}
}

// --- memory backend -------------------------------------------------------

type hit struct {
	count   int
	resetAt time.Time
}

type memoryLimiter struct {
	mu        sync.Mutex
	requests  int
	window    time.Duration
	hits      map[string]*hit
	lastSweep time.Time
}

func (l *memoryLimiter) allow(_ context.Context, key string) (bool, int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	h, ok := l.hits[key]
	if !ok || now.After(h.resetAt) {
		if len(l.hits) > 10000 && now.Sub(l.lastSweep) > l.window {
			l.sweep(now)
			l.lastSweep = now
		}
		l.hits[key] = &hit{count: 1, resetAt: now.Add(l.window)}
		return true, 0, nil
	}
	if h.count >= l.requests {
		remaining := max(int(time.Until(h.resetAt).Seconds()), 1)
		return false, remaining, nil
	}
	h.count++
	return true, 0, nil
}

func (l *memoryLimiter) sweep(now time.Time) {
	for k, h := range l.hits {
		if now.After(h.resetAt) {
			delete(l.hits, k)
		}
	}
}

// --- redis backend (atomic Lua) -------------------------------------------

var rateLimitScript = goredis.NewScript(`
local current = redis.call('INCR', KEYS[1])
if current == 1 then
    redis.call('EXPIRE', KEYS[1], ARGV[1])
end
local ttl = redis.call('TTL', KEYS[1])
if ttl < 0 then ttl = 0 end
return {current, ttl}
`)

type redisLimiter struct {
	client   *goredis.Client
	requests int
	window   time.Duration
}

func (l *redisLimiter) allow(ctx context.Context, key string) (bool, int, error) {
	secs := max(int(math.Ceil(l.window.Seconds())), 1)
	res, err := rateLimitScript.Run(ctx, l.client, []string{rateLimitKeyPrefix + key}, secs).Int64Slice()
	if err != nil {
		return false, 0, err
	}
	if len(res) != 2 {
		return false, 0, fmt.Errorf("unexpected rate-limit script result %v", res)
	}
	if res[0] > int64(l.requests) {
		return false, int(res[1]), nil
	}
	return true, 0, nil
}

const rateLimitKeyPrefix = cache.KeyPrefixRateLimit

// remoteHost returns the host portion of a TCP remote address.
func remoteHost(remoteAddr string) string {
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return h
	}
	return remoteAddr
}

// rateLimitKey derives the counter key for the legacy ip/user dimensions. It is
// kept for internal callers/tests that do not carry guard/tenant identity.
func rateLimitKey(cfg config.RateLimitConfig, ip, user string) string {
	return rateLimitKeyFor(cfg, ip, user, "", "")
}

// rateLimitKeyFor derives the counter key and includes guard/tenant identity,
// using base64url components whenever identity scope is present so values
// containing ':' cannot collide across tenants or guards.
func rateLimitKeyFor(cfg config.RateLimitConfig, ip, user, guard, tenant string) string {
	switch cfg.KeyBy {
	case "user":
		if user == "" {
			return "ip:" + ip // anonymous: fall back to IP (avoids a shared bucket)
		}
		if guard == "" && tenant == "" {
			return "user:" + user
		}
		return "user:g=" + encodeRateLimitPart(guard) + ":t=" + encodeRateLimitPart(tenant) + ":u=" + encodeRateLimitPart(user)
	case "ip+user":
		if user == "" {
			return "ip:" + ip
		}
		if guard == "" && tenant == "" {
			return "ip:" + ip + ":user:" + user
		}
		return "ip:" + encodeRateLimitPart(ip) + ":g=" + encodeRateLimitPart(guard) +
			":t=" + encodeRateLimitPart(tenant) + ":u=" + encodeRateLimitPart(user)
	default: // "ip"
		return "ip:" + ip
	}
}

func encodeRateLimitPart(s string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(s))
}
