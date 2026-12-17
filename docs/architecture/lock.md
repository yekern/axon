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
func (l *Lock) Do(ctx context.Context, fn func() error) error // Acquire→defer Release→Renew 心跳→fn
```

- **后端跟随框架 cache**：`[cache] driver=redis` 才有多实例互斥语义；`memory` 仅单机（启动期告警同 [session.md](session.md)）。
- **owner 校验**：Renew/Release 都校验 owner token，防止「锁过期被他人抢走后，原持有者误删/误续」。
- [cron.md](cron.md) 的锁重构为使用本原语；队列消费、幂等操作复用。

## 3. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-32 | 分布式锁 | 抽 cron 的 SET NX + Lua 续期/owner 校验为通用 `lock.Lock`，后端跟随框架 cache |

## 4. 任务

- T37 lock：`Acquire/Renew/Release/Do`（Lua + owner 校验）+ cron 重构复用。
