# 缓存（gocache 封装）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`cache/`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

统一缓存抽象，供业务与框架内部（验证码 [captcha.md](captcha.md)、会话 [session.md](session.md)、权限查询 [core-architecture.md](core-architecture.md)）复用，后端可切换，各组件不各自建连接。

## 2. 设计

选型 `github.com/eko/gocache/v3`，封装为 `cache.CacheInterface`，后端驱动：`memory` / `redis`（复用 go-redis）/ `ristretto`。

```go
// cache/cache.go
type CacheInterface interface {
    Get(ctx context.Context, key string) (any, bool)
    Set(ctx context.Context, key string, value any, ttl time.Duration) error
    Delete(ctx context.Context, key string) error
    Has(ctx context.Context, key string) bool
    GetAndDelete(ctx context.Context, key string) (any, bool) // 原子取出并删除（redis GETDEL/Lua，memory 加锁）
    Clear(ctx context.Context) error
}
```

- `GetAndDelete` 提供原子「取出即删」原语，供验证码 `Verify`（[captcha.md](captcha.md)）、一次性 token 等场景防并发重复使用。
- Provider `cache` 读 `[cache]`，实例化后 `Singleton("cache", …)` 进容器；
- 验证码、会话、权限查询都消费同一接口，`[cache] driver` 一处切换全局生效。

## 3. 配置

```go
type CacheConfig struct {
    Driver     string        `mapstructure:"driver"`      // memory|redis|ristretto
    DefaultTTL time.Duration `mapstructure:"default_ttl"` // 默认 TTL
}
```

```toml
[cache]
driver = "redis"      # memory | redis | ristretto
default_ttl = "5m"
```

## 4. 任务

- T3 gorm / redis / gocache Provider（连接池、单例、预热）
