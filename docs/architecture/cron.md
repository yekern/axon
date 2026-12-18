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
func New(cfg config.CronConfig, logger *zap.Logger, cache cache.CacheInterface) *Scheduler // legacy: fallback time.Local
func NewWithLocation(cfg config.CronConfig, logger *zap.Logger, cache cache.CacheInterface, fallbackLoc *time.Location) *Scheduler
func (s *Scheduler) Location() *time.Location
func (s *Scheduler) Add(spec, name string, job func(ctx context.Context) error, opts ...JobOption) error
func (s *Scheduler) Start()
func (s *Scheduler) Stop()
```

- **注册**：Provider func 里 `Add` 任务（spec + 名称 + 函数），任务本质是代码，不写在配置文件里。
- **分布式锁（leader lease）**：`lock_ttl > 0` 时，每个任务名通过 [lock.md](lock.md) 的 `lock.Lock` 持有跨调度周期的 leader 租约（key `cron:lock:<name>`），只有 leader 实例执行；租约每 `lock_ttl/3` 续期且单次续期/释放使用有界 context（不超过租约 TTL，最多 5s），持有者崩溃后最多 `lock_ttl` 过期，其它实例在下一个调度点接管；`Stop()` 等待在途任务结束后释放租约。跨周期持有避免短任务在第一个实例释放后、第二实例时钟/调度略微偏移时重复执行；续租返回失权立即标记 lost；续租错误会重试，但失败持续达到完整 `lock_ttl` 时同样标记 lost、取消当前 job 的 context（协作式任务立即停止）、记录告警，并在关闭时跳过错误释放。`lock_ttl > 0` 但 `[cache] driver=memory/ristretto` → 启动期告警（单机才可靠）；`redis` 与实现 `AtomicLockStore` 的 `database` 额外实现 `cache.DistributedLockStore` 并支持多实例锁；assemble 按实际装配的缓存后端检查（生产启用锁要求分布式后端，否则报错；非生产告警），不依赖配置字符串。
- **统一 Lease（T79）**：leader 租约改由 `lease.Lease` + `lease.Heartbeat` 提供 owner token、TTL、有界 renew/release、TTL 级失权取消与 fencing token；保留既有 key `axon:lock:cron:lock:<name>` 与 Stop/drain 语义。
- **Application 时区继承(T88)**：bootstrap 以 `app.Location()` 作为 fallback 调用 `NewWithLocation`；`cron.timezone` 非空覆盖 fallback，空时区使用 Application 时区而非全局 `time.Local`；旧 `New` 保持 `time.Local` 兼容回退，`Scheduler.Location()` 暴露生效 location。
- **健壮性**：任务 panic 恢复记日志；执行开始/结束/耗时/错误统一走 [logger.md](logger.md)；`Stop()` 挂 bootstrap defer 优雅退出并取消所有运行中任务的 context，协作式任务可立即结束等待；同实例同一任务正在执行时跳过下一次触发。
- **启停状态机**：调度器区分 stopped/running/stopping。`Stop()` 进入 stopping 并共享同一次 drain 等待；并发 `Stop()` 只等待同一 drain，任何 Stop 都不会在在途任务结束前 `closeLeases`。`Start()` 若遇到 stopping 会等待旧 drain 完成（旧租约释放、旧续租 goroutine 退出）后再启动新代，避免遗留旧租约；在 job 内于 shutdown 期间调用 `Start()` 会被明确拒绝并记录警告。
- **job 内同步 Stop**：job 内同步调用 `Stop()` 会发起同一 drain 但不会等待调用者自身结束（否则自锁），而是异步完成等待任务退出与释放租约；外部调用者仍等待完整 drain。job 必须在 `Stop()` 返回后继续返回，drain 才能完成。
- **有界 Stop 与不合作 job(T134)**：外部 `Stop()` 最多等待 `stopDrainTimeout`(2s) 让在途任务退出；超时后返回并记录 warning(含 `generation`、仍在运行的 `jobs` 与 `timeout` 字段)，同一 drain 的并发 `Stop()` 共享该 deadline。超时不会提前释放仍可能执行中的 leader lease：后台 drain 继续等待，等 job 真正退出后才 `closeLeases`(释放租约/停止 heartbeat) 并转为 stopped；若 job 永久阻塞，租约由 heartbeat 保持，进程退出后按 TTL 过期。协作式 job(响应 ctx 取消并尽快返回)仍会在 Stop 返回前完整 drain 并释放租约。任务**必须**尊重 `ctx.Done()`；`Stop()` 返回不代表阻塞 job 已停止。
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
| Q-13b | 并发 Stop/Start 与续租失权 | 显式 stopping/draining 状态共享 Stop 等待；Start 与旧租约交接串行化；续租/释放有界；续租失败达 TTL 标记 lost、取消 job ctx 且不错误释放；job 内同步 Stop 异步 drain 防死锁 |

## 5. 任务

- T18 定时任务：Scheduler + 优雅退出（锁走 [lock.md](lock.md)，验收 `go test ./cron -run 'TestAdd|TestLock|TestPanicRecover'`）
- T37 分布式锁：`lock.Lock` 通用原语，cron 重构复用
- T79 统一 Lease/Fencing 原语：cron leader lease 复用 `lease.Lease/Heartbeat`，失权回调取消 job context。
- T88 Application 时区作用域闭环：`NewWithLocation`/`Location()`、bootstrap 注入 `app.Location()`、空 `cron.timezone` 继承应用时区。
