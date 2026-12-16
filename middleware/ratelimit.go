package middleware

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/yekern/axon/config"
	axhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/router"
)

// RateLimit returns fixed-window rate-limit middleware (memory/redis; redis
// uses an atomic Lua script). The key dimension is cfg.KeyBy (ip|user|ip+user);
// exceeding the limit responds 429 with Retry-After (middleware.md §3). A
// backend error fails open (the request proceeds).
func RateLimit(cfg config.RateLimitConfig, client *goredis.Client) (router.MiddlewareFunc, error) {
	if !cfg.Enabled {
		return func(c *router.Context) { c.Next() }, nil
	}
	l, err := newLimiter(cfg, client)
	if err != nil {
		return nil, fmt.Errorf("middleware: rate limit: %w", err)
	}
	return func(c *router.Context) {
		ip := clientIPFrom(c.Request.RemoteAddr, c.Request.Header, cfg.TrustProxy)
		var user string
		if id := c.Identity(); id != nil {
			user = id.UserID
		}
		key := rateLimitKey(cfg, ip, user)

		allowed, retryAfter, err := l.allow(c.Request.Context(), key)
		if err != nil {
			logger.WithContext(c.Request.Context()).Warn("rate limit backend error", zap.Error(err))
			c.Next() // fail open on backend error
			return
		}
		if !allowed {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
			c.Fail(axhttp.ErrRateLimit)
			c.Abort()
			return
		}
		c.Next()
	}, nil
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
		remaining := int(time.Until(h.resetAt).Seconds())
		if remaining < 1 {
			remaining = 1
		}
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
	secs := int(math.Ceil(l.window.Seconds()))
	if secs < 1 {
		secs = 1
	}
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

const rateLimitKeyPrefix = "axon:ratelimit:"

// clientIPFrom resolves the client IP. When trustProxy, the first
// X-Forwarded-For (or X-Real-IP) is honored; otherwise only the remote addr.
func clientIPFrom(remoteAddr string, header http.Header, trustProxy bool) string {
	if trustProxy {
		if xff := header.Get("X-Forwarded-For"); xff != "" {
			return strings.TrimSpace(strings.Split(xff, ",")[0])
		}
		if xri := header.Get("X-Real-IP"); xri != "" {
			return strings.TrimSpace(xri)
		}
	}
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return h
	}
	return remoteAddr
}

// rateLimitKey derives the counter key from the configured dimension.
func rateLimitKey(cfg config.RateLimitConfig, ip, user string) string {
	switch cfg.KeyBy {
	case "user":
		if user == "" {
			return "ip:" + ip // anonymous: fall back to IP (avoids a shared bucket)
		}
		return "user:" + user
	case "ip+user":
		if user == "" {
			return "ip:" + ip
		}
		return "ip:" + ip + ":user:" + user
	default: // "ip"
		return "ip:" + ip
	}
}
