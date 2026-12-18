# 分布式锁（lock）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`lock/`
> 契约：无独立配置（原语）
> 取代：无｜被取代：无

## 1. 需求

跨实例互斥（定时任务防重、队列消费幂等、缓存击穿防护）。统一由 `lease.Lease` 原语提供 owner token、TTL、有界 renew/release、心跳与失权 context；`lock.Lock` 保留兼容 API,cron/session/database queue 复用同一 lease/heartbeat 语义。

## 2. 设计

```go
// lease/lease.go（统一原语）
type Store interface {
    SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
    CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
    CompareAndDelete(ctx context.Context, key, value string) (bool, error)
}
func New(store Store, key string, ttl time.Duration, opts ...Option) *Lease
func (l *Lease) Acquire(ctx context.Context) (bool, error)
func (l *Lease) Renew(ctx context.Context) (bool, error)
func (l *Lease) Release(ctx context.Context) (bool, error)
func (l *Lease) Do(ctx context.Context, fn func(context.Context) error) error
func (l *Lease) StartHeartbeat(parent context.Context, hooks HeartbeatHooks) *Heartbeat
func (l *Lease) FencingToken() uint64
func (l *Lease) CheckFencing(token uint64) error
func (l *Lease) MarkLost()
var ErrLost, ErrNotAcquired, ErrInvalid = ...
// lock/lock.go（兼容包装）
func New(cache cache.CacheInterface, name string, ttl time.Duration) *Lock
func (l *Lock) Acquire/Renew/Release/Do/DoContext(...)
func (l *Lock) FencingToken() uint64
func (l *Lock) CheckFencing(token uint64) error
```

- **后端跟随框架 cache**：`[cache] driver=redis` 才有多实例互斥语义；`memory` 仅单机（启动期告警同 [session.md](session.md)）。
- **owner 校验**：Renew/Release 都校验 owner token，防止「锁过期被他人抢走后，原持有者误删/误续」。Renew 返回 `(false, nil)` 会把当前 acquisition 标记为 lost；lost 之后的 Release 不再访问后端（直接返回 `(false, nil)`），避免对可能已有新 owner 的键做错误删除。Release 返回后端错误时仍结束本地 acquisition（清除 `held/owner` 并标记 lost）并返回原始错误；后端 key 是否仍存在由真实删除结果/TTL 决定，同一 Lease/Lock 后续 Acquire 会重新询问后端，不会因本地 `held` 残留永久返回 `ErrNotAcquired`。
- **有界 context**：单次 Renew/Release 后端调用由内部超时约束（不超过锁 TTL，最多 5s），即使调用方传入已取消的 ctx，`Do/DoContext` 清理释放仍使用 `context.WithoutCancel` + 有界超时，避免无界阻塞。
- **心跳与失权**：`Do/DoContext` 每 `ttl/3` 续期一次。Renew 返回 false 立即失权；Renew 错误会重试，但连续失败达到完整 TTL 时同样标记失权、取消 `DoContext` 传给 `fn` 的 context，并跳过释放。
- **`DoContext` 语义**：失权/续期超时时取消传入 `fn` 的 context 并返回 `ErrLost`（若 `fn` 同时返回错误则 `errors.Join`）；`fn` 成功但 Release 失败返回释放错误，否则 `fn` 错误优先；`fn` 成功但释放时发现失权返回 `ErrLost`；锁被占用返回 `ErrNotAcquired` 且不调用 `fn`。
- **`Do` 限制**：保留旧的 `fn func() error` 签名，无法把失权取消传给临界区，仅适用于短临界区；可能超过 `ttl/3` 或阻塞在下游 I/O 的临界区必须使用 `DoContext`。
- **fencing token（T79）**：每次成功 Acquire 生成递增 fencing token（默认进程内单调计数,可用 `lease.WithFencer` 注入共享持久计数器）；旧 owner/旧 token 的 `Renew`/`Release`/`CheckFencing` 均被拒绝。`Lock` 以 additive 方法暴露 `FencingToken/CheckFencing/Lost`;database queue 将 token + `locked_epoch` 一并写入/校验 SQL 条件,失权后旧 owner 的 ack/retry/DLQ 写入被拒绝。
- **统一实现**：`lease.Lease` + `lease.Heartbeat` 提供 owner token、TTL、有界 renew/release、TTL 级续租失败/最大失败次数失权、OnLost 取消回调;`lock`、cron leader lease、session 分布式锁、database queue lease 全部复用。
- [cron.md](cron.md) 的锁重构为使用本原语；队列消费、幂等操作复用。

## 3. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-32 | 分布式锁 | 抽 cron 的 SET NX + Lua 续期/owner 校验为通用 `lock.Lock`，后端跟随框架 cache |
| Q-32b | 失权与有界调用 | 心跳跟踪 lost 与 TTL 级续期失败；`DoContext` 取消临界区并返回 `ErrLost`；`Do` 仅限短临界区；T79 已抽出统一 `lease.Lease/Heartbeat` 并提供 fencing token |

## 4. 任务

- T37 lock：`Acquire/Renew/Release/Do`（Lua + owner 校验）+ cron 重构复用。
- T79 统一 Lease/Fencing 原语：`lease.Lease/Heartbeat` 抽取、fencing token、旧 owner 写入拒绝、lock/cron/session/database queue 迁移。
