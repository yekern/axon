# 缓存（cache 抽象与多后端）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`cache/{cache.go,options.go,helpers.go,drivers.go,atomic.go,result.go,legacy.go,memory.go,redis.go,ristretto.go,database*.go}`、`cache/internal/{codec,value,ttl}/*`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

统一缓存抽象，供业务与框架内部（验证码 [captcha.md](captcha.md)、会话 [session.md](session.md)、权限查询 [core-architecture.md](core-architecture.md)）复用，后端可切换，各组件不各自建连接。

## 2. 设计

自研轻量 `cache.CacheInterface`（不引入外部缓存门面库），内置后端驱动：`memory` / `redis`（复用 go-redis）/ `ristretto` / `database`（复用框架 GORM 连接），并支持 `Options.CacheDrivers` 注入自定义驱动。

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
- **下一代错误感知读取契约（T78）**:`CacheInterface` 旧签名保持兼容;内置四后端与 `LegacyCacheAdapter` 实现 `ErrorAwareReader`:`GetResult` / `GetAndDeleteResult` 返回 `ReadResult{Status: ReadMiss|ReadHit|ReadCorrupt|ReadUnavailable, Value, Err}`,`HasResult` 返回 `(bool, error)`。真 miss、损坏 payload(读时标记 `ReadCorrupt` 并 best-effort 删除条目)、后端不可用(`ReadUnavailable`+Err)被明确区分;`ReadResult` 提供 `Found()/Miss()/Corrupt()/Unavailable()`。`cache.Fetch/FetchAndDelete` 自动优先使用新契约,其次旧 `ErrorAwareCache`(T70 兼容,损坏仍映射 miss),最后 legacy `CacheInterface`(miss-only);`cache.GetChecked/GetAndDeleteChecked/HasChecked` 保留为旧兼容包装。旧自定义驱动可用 `cache.AsErrorAwareReader(c)` / `LegacyCacheAdapter` 适配;消费方迁移周期内继续兼容旧接口。Session、JWT refresh、permission、captcha、notification dedup 已迁移到新结果契约并保持 fail-closed(其中通知 dedup 为尽力而为:不可用/损坏记录日志后按至少一次投递,不丢通知)。
- **保留键空间与 Clear**:`cache/cache.go` 统一导出内部键前缀常量（lock/session/refresh/permission/captcha/notification/rate-limit）；`Clear` 在所有内置后端都跳过这些保留前缀，防止清缓存破坏锁、会话、refresh token、权限/验证码/限流运行态。`memory`/`ristretto` 在 `Set`/`Get`/`GetAndDelete` 复制可变复合值（map/slice/数组/指针/导出字段 struct），与 redis/database 的 gob 反序列化副本语义一致；含未导出字段的 struct 按不可变值处理。
- 内置后端均实现 `AtomicLockStore`（`SetNX` / `CompareAndDelete` / `CompareAndRenew`）：redis 用 SET NX/Lua，memory/ristretto 互斥锁（单实例），**database 用 SQL upsert/条件 UPDATE**（多实例可用）。redis/database 额外实现 `cache.DistributedLockStore` 密封标记，cron 启动时按**实际装配的缓存后端**校验（生产使用 memory/ristretto 或未知自定义驱动且启用锁则报错，非生产告警），不信任配置字符串或覆盖驱动名。
- **database 后端**：值用 gob 编码（与 redis 一致，`init` 预注册常用动态类型），存 `cache_entries` 表（`cache_key` 主键、`payload`、`expires_at` 索引）；`Set` 用 GORM `ON CONFLICT DO UPDATE` upsert；`GetAndDelete` 条件删除保证并发只消费一次；`DeleteByPrefix` 用 `substr(cache_key,1,n)=prefix`（跨 sqlite/mysql/postgres，规避 LIKE 通配符转义差异）；`Clear` 删除非保留键、保留锁/session/refresh/permission/captcha/notification/rate-limit 前缀；过期条目读取时惰性清理并每 256 次写入机会式批量清理；`table` 可配并做标识符校验。
- **database 表创建**：`app.env != production` 驱动打开时自动 `EnsureDatabaseCacheTable` 建表；生产不自动建表，由 `go run . migrate` 在跑完文件迁移后幂等建表（遵循 `cache.database.table`）；未迁移时写操作返回错误提示运行 `go run . migrate`；传统 `Get`/`Has`/`GetAndDelete` 仍按 miss 返回，错误感知读取会返回表不存在的后端错误（安全路径 fail-closed）；`migrate:rollback` 不删表。
- **T121 高 fan-in facade 内部整理**：公开 `cache` 包与 import 路径/96 个导出入口保持不变;内部并行化拆分:`cache/internal/codec` 承载 gob 编码与常用类型注册,`cache/internal/value` 承载内存/ristretto 深拷贝,`cache/internal/ttl` 统一 TTL 归一;`options.go` 独立构造装配,`result.go`/`legacy.go` 分离 ReadResult 契约与 legacy adapter/Fetch,`database*.go` 按 schema/driver、read、write、atomic lock 分文件;legacy adapter、corrupt/unavailable、GETDEL、AtomicLockStore/DistributedLockStore 语义不变。
- Provider `cache` 读 `[cache]`，`bootstrap.assemble` 通过 `cache.NewWithDeps(cfg.Cache, cache.Deps{Redis: rc, DB: app.DB(), Env: cfg.App.Env}, opts.CacheDrivers...)` 装配后 `app.SetCache`（`cache.New` 旧签名保留兼容）；Provider 中调用 `app.SetCache` 会同步传播到已构造的 JWT/默认 RBAC/captcha/session/cron 锁/通知去重组件（旧实例与新实例都在关闭时清理）；
- 验证码、会话、权限查询都消费同一接口，`[cache] driver` 一处切换全局生效。

## 3. 配置

```go
type CacheConfig struct {
    Driver     string              `mapstructure:"driver"`      // memory|redis|ristretto|database
    DefaultTTL time.Duration       `mapstructure:"default_ttl"` // 默认 TTL
    Database   CacheDatabaseConfig `mapstructure:"database"`
}

type CacheDatabaseConfig struct {
    Table string `mapstructure:"table"` // 默认 cache_entries
}
```

```toml
[cache]
driver = "redis"      # memory | redis | ristretto | database
default_ttl = "5m"

[cache.database]
table = "cache_entries"
```

## 4. 任务

- T3 gorm / redis / cache Provider（连接池、单例、预热）
