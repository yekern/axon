// Package cache is the unified cache abstraction with swappable backends:
// memory, redis (sharing the go-redis client), ristretto and database
// (cache.md). Each backend lives in its own file (memory.go / redis.go /
// ristretto.go / database.go), mirroring the per-driver layout used by
// filesystem/queue/sms/mail.
package cache

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// Framework-owned key namespaces inside the cache key space. Components must
// build their keys from these constants so Clear can protect runtime state.
const (
	KeyPrefixLock            = "axon:lock:"
	KeyPrefixSession         = "session:"
	KeyPrefixSessionLock     = KeyPrefixSession + "lock:"
	KeyPrefixRefresh         = "axon:refresh:"
	KeyPrefixPermission      = "perm:"
	KeyPrefixCaptcha         = "captcha:"
	KeyPrefixCaptchaImage    = KeyPrefixCaptcha + "image:"
	KeyPrefixCaptchaBehavior = KeyPrefixCaptcha + "behavior:"
	KeyPrefixNotification    = "axon:notification:"
	KeyPrefixRateLimit       = "axon:ratelimit:"
)

// reservedKeyPrefixes are preserved by Clear (locks, sessions, refresh tokens,
// permission cache, captcha challenges, notification dedup and rate-limit
// state). Business keys must not reuse these namespaces.
var reservedKeyPrefixes = []string{
	KeyPrefixLock,
	KeyPrefixSession,
	KeyPrefixRefresh,
	KeyPrefixPermission,
	KeyPrefixCaptcha,
	KeyPrefixNotification,
	KeyPrefixRateLimit,
}

// ReservedKeyPrefixes returns a copy of the framework-reserved key prefixes
// that Clear leaves untouched.
func ReservedKeyPrefixes() []string {
	return append([]string(nil), reservedKeyPrefixes...)
}

// IsReservedKey reports whether key belongs to a framework-reserved namespace.
func IsReservedKey(key string) bool {
	for _, prefix := range reservedKeyPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// CacheInterface is the cache contract consumed by business code and framework
// abilities (captcha, session, permission lookup).
type CacheInterface interface {
	Get(ctx context.Context, key string) (any, bool)
	Set(ctx context.Context, key string, value any, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	Has(ctx context.Context, key string) bool
	GetAndDelete(ctx context.Context, key string) (any, bool) // atomic consume
	DeleteByPrefix(ctx context.Context, prefix string) error
	Clear(ctx context.Context) error
}

// ErrorAwareCache is the optional read capability implemented by the built-in
// backends. It distinguishes a true cache miss from a backend failure while
// leaving the public CacheInterface signatures unchanged. Corrupt payloads
// still follow the existing delete/miss policy; transport, connection, query
// and missing-table errors are returned as errors.
//
// Custom drivers that do not implement ErrorAwareCache keep the legacy
// miss-only behavior through the GetChecked/GetAndDeleteChecked/HasChecked
// helpers; security-sensitive consumers can type-assert when available.
type ErrorAwareCache interface {
	GetWithError(ctx context.Context, key string) (any, bool, error)
	GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error)
	HasWithError(ctx context.Context, key string) (bool, error)
}

// GetChecked reads key with an error channel when the backend implements
// ErrorAwareCache, otherwise falling back to CacheInterface.Get (miss).
func GetChecked(ctx context.Context, c CacheInterface, key string) (any, bool, error) {
	if c == nil {
		return nil, false, nil
	}
	if ec, ok := c.(ErrorAwareCache); ok {
		return ec.GetWithError(ctx, key)
	}
	v, ok := c.Get(ctx, key)
	return v, ok, nil
}

// GetAndDeleteChecked atomically consumes key with an error channel when the
// backend implements ErrorAwareCache, otherwise falling back to
// CacheInterface.GetAndDelete (miss).
func GetAndDeleteChecked(ctx context.Context, c CacheInterface, key string) (any, bool, error) {
	if c == nil {
		return nil, false, nil
	}
	if ec, ok := c.(ErrorAwareCache); ok {
		return ec.GetAndDeleteWithError(ctx, key)
	}
	v, ok := c.GetAndDelete(ctx, key)
	return v, ok, nil
}

// HasChecked checks key with an error channel when the backend implements
// ErrorAwareCache, otherwise falling back to CacheInterface.Has.
func HasChecked(ctx context.Context, c CacheInterface, key string) (bool, error) {
	if c == nil {
		return false, nil
	}
	if ec, ok := c.(ErrorAwareCache); ok {
		return ec.HasWithError(ctx, key)
	}
	return c.Has(ctx, key), nil
}

// New builds the configured backend using the redis-only compatibility
// signature. Drivers requiring extra dependencies (database) should be opened
// with NewWithDeps instead. ttl of 0 in Set falls back to default_ttl. Extra
// drivers extend or override the built-ins.
func New(cfg config.CacheConfig, client *goredis.Client, drivers ...Driver) (CacheInterface, error) {
	return NewWithDeps(cfg, Deps{Redis: client}, drivers...)
}

// NewWithDeps builds the configured backend with optional dependencies
// (Redis client and/or GORM DB + env). Drivers that need them (database)
// implement DepsDriver.
func NewWithDeps(cfg config.CacheConfig, deps Deps, drivers ...Driver) (CacheInterface, error) {
	all := mergeDrivers(defaultDrivers(), drivers)
	for _, drv := range all {
		if drv.Name() == cfg.Driver {
			if dd, ok := drv.(DepsDriver); ok {
				return dd.OpenWithDeps(cfg, deps)
			}
			return drv.Open(cfg, deps.Redis)
		}
	}
	return nil, fmt.Errorf("cache: unsupported driver %q", cfg.Driver)
}

const cloneDepthLimit = 64

// cloneCacheValue deep-copies mutable composites returned/stored by the
// in-process backends so they match the value isolation of the serialized
// redis/database backends. Structs containing unexported fields (for example
// time.Time) are treated as immutable and kept by value/reference; callers
// must not mutate such stored objects concurrently.
func cloneCacheValue(v any) any {
	if v == nil {
		return nil
	}
	return cloneCacheReflect(reflect.ValueOf(v), 0).Interface()
}

func cloneCacheReflect(v reflect.Value, depth int) reflect.Value {
	if !v.IsValid() || depth > cloneDepthLimit {
		return v
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		elem := cloneCacheReflect(v.Elem(), depth+1)
		out := reflect.New(v.Type()).Elem()
		if elem.IsValid() && elem.Type().AssignableTo(v.Type()) {
			out.Set(elem)
			return out
		}
		if elem.IsValid() && elem.Type().Implements(v.Type()) {
			out.Set(elem)
		}
		return out
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		elem := cloneCacheReflect(v.Elem(), depth+1)
		if !elem.IsValid() || elem.Type() != v.Type().Elem() {
			return v
		}
		p := reflect.New(v.Type().Elem())
		p.Elem().Set(elem)
		return p
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			key := cloneCacheReflect(iter.Key(), depth+1)
			if !key.IsValid() || !key.Type().AssignableTo(v.Type().Key()) {
				key = iter.Key()
			}
			val := cloneCacheReflect(iter.Value(), depth+1)
			if !val.IsValid() || !val.Type().AssignableTo(v.Type().Elem()) {
				val = iter.Value()
			}
			out.SetMapIndex(key, val)
		}
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			elem := cloneCacheReflect(v.Index(i), depth+1)
			if elem.IsValid() && elem.Type().AssignableTo(v.Type().Elem()) {
				out.Index(i).Set(elem)
			} else {
				out.Index(i).Set(v.Index(i))
			}
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := 0; i < v.Len(); i++ {
			elem := cloneCacheReflect(v.Index(i), depth+1)
			if elem.IsValid() && elem.Type().AssignableTo(v.Type().Elem()) {
				out.Index(i).Set(elem)
			} else {
				out.Index(i).Set(v.Index(i))
			}
		}
		return out
	case reflect.Struct:
		// Reflection cannot set unexported fields; treat such structs as
		// immutable values rather than risking a broken copy.
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).PkgPath != "" {
				return v
			}
		}
		out := reflect.New(v.Type()).Elem()
		for i := 0; i < v.NumField(); i++ {
			elem := cloneCacheReflect(v.Field(i), depth+1)
			if elem.IsValid() && elem.Type().AssignableTo(v.Type().Field(i).Type) {
				out.Field(i).Set(elem)
			} else {
				out.Field(i).Set(v.Field(i))
			}
		}
		return out
	default:
		return v
	}
}
