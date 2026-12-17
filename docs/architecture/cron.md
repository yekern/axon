# 定时任务（cron）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`cron/`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

cron 调度 + 分布式锁，多实例部署只跑一份。

## 2. 设计

选型 `github.com/robfig/cron/v3`（标准 cron 库，支持秒级解析）。薄封装：

```go
// cron/scheduler.go
type Scheduler struct {
    cron   *cron.Cron
    logger *zap.Logger
}
func New(cfg config.CronConfig, logger *zap.Logger, cache cache.CacheInterface) *Scheduler
func (s *Scheduler) Add(spec, name string, job func(ctx context.Context) error, opts ...JobOption) error
func (s *Scheduler) Start()
func (s *Scheduler) Stop()
```

- **注册**：Provider func 里 `Add` 任务（spec + 名称 + 函数），任务本质是代码，不写在配置文件里。
- **分布式锁（leader lease）**：`lock_ttl > 0` 时，每个任务名通过 [lock.md](lock.md) 的 `lock.Lock` 持有跨调度周期的 leader 租约（key `cron:lock:<name>`），只有 leader 实例执行；租约每 `lock_ttl/3` 续期，持有者崩溃后最多 `lock_ttl` 过期，其它实例在下一个调度点接管；`Stop()` 等待在途任务结束后释放租约。跨周期持有避免短任务在第一个实例释放后、第二实例时钟/调度略微偏移时重复执行；租约丢失时取消当前 job 的 context（协作式任务立即停止）并记录告警。`lock_ttl > 0` 但 `[cache] driver=memory/ristretto` → 启动期告警（单机才可靠）；`redis` 与实现 `AtomicLockStore` 的 `database` 额外实现 `cache.DistributedLockStore` 并支持多实例锁；assemble 按实际装配的缓存后端检查（生产启用锁要求分布式后端，否则报错；非生产告警），不依赖配置字符串。
- **健壮性**：任务 panic 恢复记日志；执行开始/结束/耗时/错误统一走 [logger.md](logger.md)；`Stop()` 挂 bootstrap defer 优雅退出并取消所有运行中任务的 context，协作式任务可立即结束等待；同实例同一任务正在执行时跳过下一次触发。
- **启停**：随 `serve` 命令启动（与 HTTP/队列消费者同进程），`[cron] enabled=false` 关闭；后续可拆独立 `cron:run` 命令。

## 3. 配置

```go
type CronConfig struct {
    Enabled  bool   `mapstructure:"enabled"`
    Timezone string `mapstructure:"timezone"` // Asia/Shanghai
    LockTTL  int    `mapstructure:"lock_ttl"` // 秒，leader 租约 TTL（故障接管窗口；任务运行中持续续期）
}
```

```toml
[cron]
enabled = true
timezone = "Asia/Shanghai"
lock_ttl = 60          # leader 租约 TTL（秒），>0 启用；跨实例需共享 redis/database cache
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-13 | 定时任务 | robfig/cron/v3 + Redis 分布式锁防多实例重复执行 |

## 5. 任务

- T18 定时任务：Scheduler + 优雅退出（锁走 [lock.md](lock.md)，验收 `go test ./cron -run 'TestAdd|TestLock|TestPanicRecover'`）
- T37 分布式锁：`lock.Lock` 通用原语，cron 重构复用
