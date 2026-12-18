# 缓存、Redis 与分布式锁

> 状态:已确认|日期:2026-12-17
> 关联代码:`cache/`、`redis/`、`lock/`、`config/data.go`、`app_cache.go`
> 契约:[cache.md](../architecture/cache.md)、[lock.md](../architecture/lock.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[redis]
addr = "127.0.0.1:6379"
password = ""
db = 0
pool_size = 100

[cache]
driver = "memory"              # memory | redis | ristretto | database
default_ttl = "5m"
# [cache.database]
# table = "cache_entries"      # database 驱动缓存表(migrate 管理)

[queue]
# 队列若使用 redis 会复用同一个 go-redis 客户端
```

- 生产环境强制使用 `redis` 或 `database`(实现 `DistributedLockStore` 的共享后端);`memory`/`ristretto` 是进程内单实例,cache.driver=memory/ristretto 在生产启动直接失败(configcheck/assemble 会提示需要多实例共享 cache)。本地/开发/测试仍可使用 memory/ristretto。
- `redis` 连接在 bootstrap 启动时 Ping 校验;业务可直接获取 `app.Redis()`(go-redis v9 `*redis.Client`)执行原生命令。

## 2. Cache API

`cache.CacheInterface` 由 `app.Cache()` 返回:

```go
ctx := context.Background()
c := app.Cache()

// 写入(ttl=0 使用 CacheConfig.DefaultTTL)
err := c.Set(ctx, "user:42", map[string]string{"name": "alice"}, 10*time.Minute)

// 读取:值为 any,后端反序列化(redis/database 使用 gob)
v, ok := c.Get(ctx, "user:42")
exists := c.Has(ctx, "user:42")

// 删除 / 按前缀清理 / 清空
_ = c.Delete(ctx, "user:42")
_ = c.DeleteByPrefix(ctx, "user:")
_ = c.Clear(ctx)

// 原子消费一次(验证码/一次性 token 等)
_ = c.Set(ctx, "once:42", "ok", time.Minute)
v, ok = c.GetAndDelete(ctx, "once:42") // 第二次返回 false
```

- **错误语义读取(T78,推荐)**:`cache.Fetch(ctx, c, key)` / `cache.FetchAndDelete(ctx, c, key)` 返回 `cache.ReadResult`:`ReadMiss`/`ReadHit`/`ReadCorrupt`/`ReadUnavailable`,用 `Status`(或 `r.Found()/r.Miss()/r.Corrupt()/r.Unavailable()`)判断;`Err` 在后端故障或损坏 payload 时携带诊断原因。损坏条目读取时 best-effort 删除;旧 `Get`/`Has` 仍按 miss 返回,旧 `CacheInterface` 兼容。内置四后端实现 `ErrorAwareReader`;旧自定义驱动可通过 `cache.AsErrorAwareReader` / `cache.LegacyCacheAdapter` 适配,未适配的旧驱动仍按 miss-only 兼容。
- **框架消费者迁移**:session、JWT refresh、permission、captcha、notification dedup 已使用新契约并 fail-closed(通知 dedup 不可用/损坏时记录告警并按至少一次投递,不丢通知);锁/队列内部继续使用带 error 的 `AtomicLockStore`/驱动原生契约。迁移完成后 `CacheInterface` 的 legacy miss-only 方法保留为业务兼容入口。
- 自定义复杂类型存入 redis/database 前需在业务初始化时 `gob.Register(MyStruct{})`。
- `redis`/`database` 后端 `Get` 返回 gob 反序列化副本;`memory`/`ristretto` 在 `Set` 与 `Get`/`GetAndDelete` 时对 map、slice、数组、指针和导出字段 struct 做复制，修改原值或返回的 map/slice 不会污染缓存内容。含未导出字段的 struct（如 `time.Time`）按不可变值/引用处理，调用方仍不应并发修改缓存中的可变对象；更新时整体 `Set` 新值。
- **键命名空间与 Clear 保护**:框架内部使用统一常量（`cache.KeyPrefixLock`=`axon:lock:`、`KeyPrefixSession`=`session:`、`KeyPrefixSessionLock`=`session:lock:`、`KeyPrefixRefresh`=`axon:refresh:`、`KeyPrefixPermission`=`perm:`、`KeyPrefixCaptcha`=`captcha:`、`KeyPrefixNotification`=`axon:notification:`、`KeyPrefixRateLimit`=`axon:ratelimit:`）。`Clear` 会跳过 `cache.ReservedKeyPrefixes()` 中的保留前缀：锁、session 数据/锁、refresh token、权限缓存、验证码、通知去重和限流键不会被清空，普通业务键照常删除；`Delete`/`DeleteByPrefix` 仍按显式键操作，业务不要占用这些保留前缀。

## 3. 分布式锁

`lock.New(cache, name, ttl)` 基于 cache 的 `AtomicLockStore`(redis Lua / database / memory 实现 SET NX + owner 校验):

```go
l := lock.New(app.Cache(), "order:42:pay", 30*time.Second)

// 方式一:DoContext 自动续期 + defer Release(含 panic 恢复路径仍释放)
// 失权或续期失败达到 TTL 时传入 fn 的 ctx 会被取消,DoContext 返回 ErrLost
err := l.DoContext(ctx, func(ctx context.Context) error {
    // 临界区;尊重 ctx 取消,并传给下游 DB/HTTP
    return processOrder(ctx, 42)
})
if errors.Is(err, lock.ErrNotAcquired) {
    // 其他实例/协程持有锁
}
if errors.Is(err, lock.ErrLost) {
    // 租约已失权;临界区 ctx 已取消,不要继续依赖已失效的互斥假设
}

// 旧签名 Do(fn func() error) 保留,仅供短临界区;fn 无法感知失权取消
_ = l.Do(ctx, func() error { return quickUpdate() })

// 方式二:手动 Acquire/Renew/Release(都返回 (bool, error);false=未抢到/所有权已丢失)
ok, err := l.Acquire(ctx)
if err != nil || !ok { return err }
defer l.Release(ctx)
if ok, err := l.Renew(ctx); err != nil || !ok { return err } // 长任务手动续期
```

- 锁过期后被他人重新获取时,原 owner 的 `Release`/`Renew` 返回 `(false, nil)` 而不会误删或误续;`Do`/`DoContext` 会把释放时的 `false` 转为 `lock.ErrLost`。lost 之后不会再对后端执行删除。
- `Release` 后端调用返回错误时仍会结束本地持有并标记 lost,原始错误返回调用方;不会因本地状态残留让同一 Lock/Lease 永久返回 `ErrNotAcquired`,恢复后 `Acquire`/`Do` 按后端真实状态（键是否已删除/过期）决定。
- **统一 lease/fencing（T79）**：`lease.Lease/Heartbeat` 是 lock/cron/session/database queue 共用原语；`FencingToken()` 每次成功 Acquire 递增（默认进程内单调，可用 `lease.WithFencer` 注入共享持久计数器），`CheckFencing(token)` 拒绝旧 token/已失权 owner。database queue 通过 `locked_by` + `locked_epoch` 在 SQL 更新条件中执行 fencing，旧 owner 失权后的续租/ack/重试/死信写入被拒绝。
- 心跳每 `ttl/3` 续期一次;Renew 持续报错达到完整 TTL 也会标记 lost、取消 `DoContext` 临界区 ctx 并返回 `ErrLost`。Renew/Release 单次后端调用有界(不超过 TTL,最多 5s),不会无限阻塞。
- `DoContext` 返回 `ErrLost` 时说明互斥保证已失效:应用应停止/回滚当前临界区并按业务幂等语义处理;`Do` 的旧签名无法取消临界区,只适合短操作。
- 锁 key 在 cache 键空间内带 `axon:lock:` 前缀命名空间,不会与普通业务缓存键冲突。
- 没有 `AtomicLockStore` 的后端(不应出现于内置实现)或非法参数会直接返回错误。
- 不要用小 TTL + 不续期;可能超过 `ttl/3` 或会阻塞的长任务使用 `DoContext` 或手动 `Renew`。

## 4. 示例与验证

- 生成项目:`examples/cache.go`(`CacheDemo`、`LockDemo`)。
- 相关能力:session/captcha/权限缓存/cron 锁内部复用 cache;详见各自文档。

## 5. 常见问题

- **redis get 返回 `[]byte` vs `string`**:本地用 `app.Redis()` 原生命令时自行 scan;cache 后端已处理值的序列化。
- **多实例 session/验证码/限流不共享**:检查 `[cache] driver` 是否仍为 `memory`/`ristretto`(生产环境启动会直接拒绝;改为 `redis` 或 `database` 共享后端)。
- **锁的 TTL 太短**:`DoContext` 的心跳会按 TTL/3 续期;仍需保证临界区尊重传入的 `ctx`,否则失权后无法及时停止。
