package cache

import (
	"bytes"
	"context"
	"encoding/gob"
	"fmt"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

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

func (c *redisCache) key(k string) string { return redisKeyPrefix + k }

func (c *redisCache) Get(ctx context.Context, key string) (any, bool) {
	b, err := c.client.Get(ctx, c.key(key)).Bytes()
	if err != nil {
		return nil, false
	}
	v, err := decode(b)
	if err != nil {
		return nil, false
	}
	return v, true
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
	n, err := c.client.Exists(ctx, c.key(key)).Result()
	return err == nil && n > 0
}

func (c *redisCache) GetAndDelete(ctx context.Context, key string) (any, bool) {
	b, err := c.client.GetDel(ctx, c.key(key)).Bytes()
	if err != nil {
		return nil, false
	}
	v, err := decode(b)
	if err != nil {
		return nil, false
	}
	return v, true
}

func (c *redisCache) DeleteByPrefix(ctx context.Context, prefix string) error {
	iter := c.client.Scan(ctx, 0, c.key(prefix)+"*", 0).Iterator()
	for key := range iter.Vals(ctx) {
		if err := c.client.Del(ctx, key).Err(); err != nil {
			return err
		}
	}
	return iter.Err()
}

func (c *redisCache) Clear(ctx context.Context) error {
	return c.DeleteByPrefix(ctx, "")
}

// encode gob-encodes a cache value. Built-in types (string, numbers, bool,
// []byte, time.Time, and their slices/maps) round-trip without setup; custom
// structs must be registered once via gob.Register(Type{}) at init.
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
