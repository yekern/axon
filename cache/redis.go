package cache

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// init pre-registers the common dynamic types that business code stores in the
// cache. gob requires the concrete type be registered before an interface value
// is encoded/decoded; primitives and slices of primitives are pre-registered,
// but time.Time and maps are not.
func init() {
	gob.Register(time.Time{})
	gob.Register(map[string]string{})
	gob.Register(map[string]any{})
	gob.Register([]map[string]string{})
	gob.Register(map[string][]string{})
}

// redisKeyPrefix namespaces cache keys so Clear never touches queue/session
// keys sharing the same redis DB.
const redisKeyPrefix = "axon:cache:"

// redisCache is the redis backend: gob-serialized values with server-side TTL.
// GetAndDelete uses GETDEL (atomic consume); Clear scans the prefix.
type redisCache struct {
	client *goredis.Client
	ttl    time.Duration
}

func newRedisCache(client *goredis.Client, ttl time.Duration) *redisCache {
	return &redisCache{client: client, ttl: ttl}
}

// redisDriver registers the redis backend, which reuses the framework client.
type redisDriver struct{}

func (redisDriver) Name() string { return "redis" }
func (redisDriver) Open(cfg config.CacheConfig, client *goredis.Client) (CacheInterface, error) {
	if client == nil {
		return nil, errors.New("cache: redis driver requires a redis client")
	}
	return newRedisCache(client, cfg.DefaultTTL), nil
}

func (c *redisCache) key(k string) string { return redisKeyPrefix + k }

func (c *redisCache) Get(ctx context.Context, key string) (any, bool) {
	v, ok, _ := c.GetWithError(ctx, key)
	return v, ok
}

func (c *redisCache) GetWithError(ctx context.Context, key string) (any, bool, error) {
	r := c.GetResult(ctx, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

func (c *redisCache) GetResult(ctx context.Context, key string) ReadResult {
	b, err := c.client.Get(ctx, c.key(key)).Bytes()
	if err != nil {
		if errors.Is(err, goredis.Nil) {
			return ReadResult{Status: ReadMiss}
		}
		return ReadResult{Status: ReadUnavailable, Err: fmt.Errorf("cache: redis get: %w", err)}
	}
	v, err := decode(b)
	if err != nil {
		// Drop undecodable payloads so Has stays consistent with Get.
		_ = c.client.Del(ctx, c.key(key)).Err()
		return ReadResult{Status: ReadCorrupt, Err: fmt.Errorf("cache: redis decode: %w", err)}
	}
	return ReadResult{Status: ReadHit, Value: v}
}

func (c *redisCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if ttl == 0 {
		ttl = c.ttl
	}
	b, err := encode(value)
	if err != nil {
		return err
	}
	return c.client.Set(ctx, c.key(key), b, ttl).Err()
}

func (c *redisCache) Delete(ctx context.Context, key string) error {
	return c.client.Del(ctx, c.key(key)).Err()
}

func (c *redisCache) Has(ctx context.Context, key string) bool {
	ok, _ := c.HasWithError(ctx, key)
	return ok
}

func (c *redisCache) HasResult(ctx context.Context, key string) (bool, error) {
	return c.HasWithError(ctx, key)
}

func (c *redisCache) HasWithError(ctx context.Context, key string) (bool, error) {
	n, err := c.client.Exists(ctx, c.key(key)).Result()
	if err != nil {
		return false, fmt.Errorf("cache: redis exists: %w", err)
	}
	return n > 0, nil
}

func (c *redisCache) GetAndDelete(ctx context.Context, key string) (any, bool) {
	v, ok, _ := c.GetAndDeleteWithError(ctx, key)
	return v, ok
}

func (c *redisCache) GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error) {
	r := c.GetAndDeleteResult(ctx, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

func (c *redisCache) GetAndDeleteResult(ctx context.Context, key string) ReadResult {
	b, err := c.client.GetDel(ctx, c.key(key)).Bytes()
	if err != nil {
		if errors.Is(err, goredis.Nil) {
			return ReadResult{Status: ReadMiss}
		}
		return ReadResult{Status: ReadUnavailable, Err: fmt.Errorf("cache: redis getdel: %w", err)}
	}
	v, err := decode(b)
	if err != nil {
		return ReadResult{Status: ReadCorrupt, Err: fmt.Errorf("cache: redis decode: %w", err)}
	}
	return ReadResult{Status: ReadHit, Value: v}
}

// --- atomic lock capability (AtomicLockStore) ------------------------------

// normalizeTTL applies the backend default and clamps negative durations to 0
// (no expiry) so all backends agree on the meaning of non-positive TTLs.
func (c *redisCache) normalizeTTL(ttl time.Duration) time.Duration {
	if ttl == 0 {
		ttl = c.ttl
	}
	if ttl < 0 {
		return 0
	}
	return ttl
}

// compareAndDeleteScript removes the key only when it still holds the caller's
// token, so an owner whose lock expired (and was taken over) cannot delete
// another owner's lock.
var compareAndDeleteScript = goredis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
	return redis.call('DEL', KEYS[1])
end
return 0
`)

// compareAndRenewScript extends the key's TTL only when it still holds the
// caller's token, so a stale owner cannot extend someone else's lock.
var compareAndRenewScript = goredis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
	if tonumber(ARGV[2]) > 0 then
		return redis.call('PEXPIRE', KEYS[1], ARGV[2])
	end
	-- PERSIST returns 0 when the key already has no TTL; that is still a
	-- successful renew, so always report 1 after the owner check passes.
	redis.call('PERSIST', KEYS[1])
	return 1
end
return 0
`)

func (*redisCache) distributedLockStore() {}

func (c *redisCache) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	ttl = c.normalizeTTL(ttl)
	return c.client.SetNX(ctx, c.key(key), value, ttl).Result()
}

func (c *redisCache) CompareAndDelete(ctx context.Context, key, value string) (bool, error) {
	n, err := compareAndDeleteScript.Run(ctx, c.client, []string{c.key(key)}, value).Int()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (c *redisCache) CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	ttl = c.normalizeTTL(ttl)
	ms := ttl.Milliseconds()
	if ttl > 0 && ms < 1 {
		ms = 1
	}
	n, err := compareAndRenewScript.Run(ctx, c.client, []string{c.key(key)}, value, ms).Int()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (c *redisCache) DeleteByPrefix(ctx context.Context, prefix string) error {
	// Escape glob metacharacters so the prefix is matched literally — the
	// memory/ristretto backends use strings.HasPrefix, and an unescaped '*'
	// or '[' in a caller-supplied prefix would over-match and delete unrelated
	// keys (e.g. RevokeAll with a wildcard-containing user ID).
	iter := c.client.Scan(ctx, 0, c.key(escapeGlob(prefix))+"*", 0).Iterator()
	for key := range iter.Vals(ctx) {
		if err := c.client.Del(ctx, key).Err(); err != nil {
			return err
		}
	}
	return iter.Err()
}

// escapeGlob escapes redis glob metacharacters so they match literally.
func escapeGlob(s string) string {
	return strings.NewReplacer(
		`\`, `\\`,
		`*`, `\*`,
		`?`, `\?`,
		`[`, `\[`,
		`]`, `\]`,
	).Replace(s)
}

func (c *redisCache) Clear(ctx context.Context) error {
	prefix := c.key("")
	iter := c.client.Scan(ctx, 0, escapeGlob(prefix)+"*", 0).Iterator()
	for key := range iter.Vals(ctx) {
		logical := strings.TrimPrefix(key, prefix)
		if IsReservedKey(logical) {
			continue
		}
		if err := c.client.Del(ctx, key).Err(); err != nil {
			return err
		}
	}
	return iter.Err()
}

// encode gob-encodes a cache value. Primitives, slices of primitives, time.Time,
// and the map types registered in init round-trip without setup; any other
// dynamic type (custom structs, other maps) must be registered once via
// gob.Register(Type{}) before first use.
func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	// Encode the interface (&v), not the concrete value, so gob records the
	// dynamic type and can reconstruct it on decode.
	if err := gob.NewEncoder(&buf).Encode(&v); err != nil {
		return nil, fmt.Errorf("cache: encode: %w", err)
	}
	return buf.Bytes(), nil
}

func decode(b []byte) (any, error) {
	var v any
	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(&v); err != nil {
		return nil, fmt.Errorf("cache: decode: %w", err)
	}
	return v, nil
}
