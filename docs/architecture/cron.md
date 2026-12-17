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
- **分布式锁**：`lock_ttl > 0` 时启用——用 [lock.md](lock.md) 的 `lock.Lock`（后端跟随 gocache），执行前 `Acquire` 抢锁（owner token），多实例只跑一份；续期/释放/崩溃恢复由 `lock.Lock` 提供。`lock_ttl > 0` 但 `[cache] driver=memory/ristretto` → 启动期告警（单机才可靠）；`redis` 与实现 `AtomicLockStore` 的 `database` 额外实现 `cache.DistributedLockStore` 并支持多实例锁；assemble 按实际装配的缓存后端检查（生产启用锁要求分布式后端，否则报错；非生产告警），不依赖配置字符串。
- **健壮性**：任务 panic 恢复记日志；执行开始/结束/耗时/错误统一走 [logger.md](logger.md)；`Stop()` 挂 bootstrap defer 优雅退出。
- **启停**：随 `serve` 命令启动（与 HTTP/队列消费者同进程），`[cron] enabled=false` 关闭；后续可拆独立 `cron:run` 命令。

## 3. 配置

```go
type CronConfig struct {
    Enabled  bool   `mapstructure:"enabled"`
    Timezone string `mapstructure:"timezone"` // Asia/Shanghai
    LockTTL  int    `mapstructure:"lock_ttl"` // 秒，分布式锁 TTL（长任务取最长执行时长）
}
```

```toml
[cron]
enabled = true
timezone = "Asia/Shanghai"
lock_ttl = 60          # 分布式锁 TTL（秒），>0 启用；需 >= 单任务最长执行时长
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-13 | 定时任务 | robfig/cron/v3 + Redis 分布式锁防多实例重复执行 |

## 5. 任务

- T18 定时任务：Scheduler + 优雅退出（锁走 [lock.md](lock.md)，验收 `go test ./cron -run 'TestAdd|TestLock|TestPanicRecover'`）
- T37 分布式锁：`lock.Lock` 通用原语，cron 重构复用
