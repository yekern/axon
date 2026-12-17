# 分布式锁（lock）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`lock/`
> 契约：无独立配置（原语）
> 取代：无｜被取代：无

## 1. 需求

跨实例互斥（定时任务防重、队列消费幂等、缓存击穿防护）。把 [cron.md](cron.md) 里已有的 `SET NX` + Lua 续期抽成通用原语，供多处复用。

## 2. 设计

```go
// lock/lock.go
type Lock struct {
    cache cache.CacheInterface  // 后端跟随框架 cache，保持一致
    name  string
    ttl   time.Duration
    owner string                 // owner token（crypt.Random）
}
func New(cache cache.CacheInterface, name string, ttl time.Duration) *Lock
func (l *Lock) Acquire(ctx context.Context) (bool, error)   // SET NX PX，成功记 owner
func (l *Lock) Renew(ctx context.Context) (bool, error)      // Lua：校验 owner 后续期（防过期续到别人）
func (l *Lock) Release(ctx context.Context) (bool, error)    // Lua：compare owner 后删除（不误删他人锁）
func (l *Lock) Do(ctx context.Context, fn func() error) error // 兼容入口：短临界区；fn 无法感知失权取消
func (l *Lock) DoContext(ctx context.Context, fn func(context.Context) error) error
```

- **后端跟随框架 cache**：`[cache] driver=redis` 才有多实例互斥语义；`memory` 仅单机（启动期告警同 [session.md](session.md)）。
- **owner 校验**：Renew/Release 都校验 owner token，防止「锁过期被他人抢走后，原持有者误删/误续」。Renew 返回 `(false, nil)` 会把当前 acquisition 标记为 lost；lost 之后的 Release 不再访问后端（直接返回 `(false, nil)`），避免对可能已有新 owner 的键做错误删除。
- **有界 context**：单次 Renew/Release 后端调用由内部超时约束（不超过锁 TTL，最多 5s），即使调用方传入已取消的 ctx，`Do/DoContext` 清理释放仍使用 `context.WithoutCancel` + 有界超时，避免无界阻塞。
- **心跳与失权**：`Do/DoContext` 每 `ttl/3` 续期一次。Renew 返回 false 立即失权；Renew 错误会重试，但连续失败达到完整 TTL 时同样标记失权、取消 `DoContext` 传给 `fn` 的 context，并跳过释放。
- **`DoContext` 语义**：失权/续期超时时取消传入 `fn` 的 context 并返回 `ErrLost`（若 `fn` 同时返回错误则 `errors.Join`）；`fn` 成功但 Release 失败返回释放错误，否则 `fn` 错误优先；`fn` 成功但释放时发现失权返回 `ErrLost`；锁被占用返回 `ErrNotAcquired` 且不调用 `fn`。
- **`Do` 限制**：保留旧的 `fn func() error` 签名，无法把失权取消传给临界区，仅适用于短临界区；可能超过 `ttl/3` 或阻塞在下游 I/O 的临界区必须使用 `DoContext`。
- [cron.md](cron.md) 的锁重构为使用本原语；队列消费、幂等操作复用。

## 3. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-32 | 分布式锁 | 抽 cron 的 SET NX + Lua 续期/owner 校验为通用 `lock.Lock`，后端跟随框架 cache |
| Q-32b | 失权与有界调用 | 心跳跟踪 lost 与 TTL 级续期失败；`DoContext` 取消临界区并返回 `ErrLost`；`Do` 仅限短临界区；继续沿用当前 lease API，统一 fencing 留未来版本 |

## 4. 任务

- T37 lock：`Acquire/Renew/Release/Do`（Lua + owner 校验）+ cron 重构复用。
