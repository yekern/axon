# 定时任务(cron)

> 状态:已确认|日期:2026-12-17
> 关联代码:`cron/`、`config/cron.go`、`app_cron.go`、`internal/tasks`
> 契约:[cron.md](../architecture/cron.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[cron]
enabled = true
timezone = ""              # 空跟随 app.timezone;支持 IANA 时区(如 Asia/Shanghai)
lock_ttl = 60              # 秒;leader 租约/故障接管窗口(启用共享锁时)
```

- `lock_ttl > 0` 且启用时,每个任务持有跨周期的 leader 租约(`cron:lock:<name>`),只有 leader 实例执行;短任务不会在 release 后被另一实例因调度/时钟偏移重复执行;租约每 `lock_ttl/3` 续期且单次续期/释放有界,持有者崩溃后最多 `lock_ttl` 过期由其它实例接管;续租返回失权或错误持续达到 `lock_ttl` 时标记 lost、当前 job ctx 会被取消并跳过错误释放。`cache` 后端必须实现 `AtomicLockStore`(内置后端都实现),跨实例要求 `redis`/`database`;`memory`/`ristretto` 在 local/dev 下仅单实例互斥并输出告警,production 启动会直接拒绝;`Add` 也会在后端不支持原子锁时返回错误。
- 两台机器部署要求:`app.env=production`、`[cache] driver=redis`(或 database,共享同一后端)且 `[cron] enabled=true`、`lock_ttl>0`;生成项目默认 `cache.driver=memory` 仅适合单机,生产多实例启动会因该组合报错。
- scheduler 在 `serve` 启动时 `Start()`,优雅关闭时 `Stop()`(取消运行中 job ctx/等待完成并释放 leader 租约)。
- **时区继承(T88)**:bootstrap 通过 `cron.NewWithLocation(..., app.Location())` 构造调度器;`cron.timezone` 非空时优先使用该 IANA 时区,为空时继承所属 Application 的 `app.timezone`(`app.Location()`),不再依赖进程全局 `time.Local`。直接调用旧 `cron.New` 且不传 location 时仍保留 `time.Local` 兼容回退;`Scheduler.Location()` 可查询生效时区。显式 `cron.timezone` 非法会在配置校验/构造阶段告警并保留 fallback location。

## 2. 注册任务

```go
// 方式一:Provider 中直接 Add(支持 6 段 cron 含秒,或 @every 1h 等描述符)
if err := app.Cron().Add(
    "0 */5 * * * *",              // 每 5 分钟
    "cleanup-expired-tokens",
    func(ctx context.Context) error {
        return cleanup(ctx)
    },
    cron.WithTimeout(2*time.Minute), // 单次执行超时;超时取消 ctx
); err != nil { return err }

// 方式二:生成项目 internal/tasks 注册表(自动接线,推荐)
func init() {
    Register(func(s *cron.Scheduler) error {
        return s.Add("@every 1h", "send-digest", func(ctx context.Context) error {
            // TODO
            return nil
        }, cron.WithTimeout(5*time.Minute))
    })
}
```

- 生成项目 `app/providers/cron.go` 的 `CronServiceProvider` 会在 bootstrap 时调用 `tasks.Apply(app.Cron())`;`serve` 启动调度器后自动运行。
- 新增任务:`axon make task SendDigest` -> `internal/tasks/send_digest.go`,通过 `init` 注册。
- 同名任务重复添加会报错;任务 panic 会被 recover 记录日志并返回错误,不击穿调度器。

## 3. 手动控制(测试/Worker)

```go
s := app.Cron()
s.Start()
defer s.Stop()
if s.Running() { /* ... */ }
```

- 独立 worker 默认**不**启动 cron(只在 `serve` 启动);需要单独跑定时任务时自行在命令里调用 `Start/Stop`。
- `Stop()` 可并发调用:多次调用共享同一次 drain,在途任务结束前不会释放 leader 租约。drain 期间调用 `Start()` 会等待旧 drain 完成后再启动,不遗留旧续租 goroutine。
- `Stop()` 有界:外部调用最多等待内部 2s drain 超时,超时后返回并记录 warning(含 generation 与仍在运行的 job);不会提前释放仍可能执行中的 leader 租约,后台等 job 真正退出后才释放租约并转为 stopped。协作式 job(响应 `ctx.Done()` 并尽快返回)会在 Stop 返回前完整 drain 并释放租约。**job 必须尊重 ctx**;`Stop()` 返回不代表阻塞 job 已停止。
- 在 job 内同步调用 `Stop()` 是安全的:它发起停止并立即返回给该 job,后台完成等待任务退出与租约释放;外部调用者仍会等待完整停止。job 应在 `Stop()` 返回后继续结束。

## 4. 示例与验证

- 生成项目:`examples/cron.go` 的 `CronDemo`(向 app.Cron 添加 `@every 1h` 示例);`axon make task Cleanup` 生成 `internal/tasks/cleanup.go`。
- 生成项目 `go run . serve` 启动日志包含 `cron: scheduler started`;任务注册失败会在 bootstrap 阶段报错退出。
- 测试:`go test ./cron` 覆盖调度、超时、panic、锁/续期、优雅停止。

## 5. 注意

- cron spec 支持 robfig/cron 标准语法;错误 spec 在 Add 时返回 error(含 `TZ=` 畸形输入保护)。
- 多实例务必使用共享 cache + 不同 `snowflake_node`;否则每个实例都会执行同一任务。`lock_ttl` 现在表示 leader 故障接管窗口(任务执行期间持续续期,不再需要 >= 单任务最长时长);租约丢失/网络分区等极端情况下仍可能发生接管,业务任务应尽量幂等。
- 长任务设置 `WithTimeout` 并在业务中尊重 `ctx.Done()`,避免关闭时长时间阻塞或触发 2s Stop 超时(超时后租约会保留到任务真正退出)。协作式任务都应在失权(`ctx.Done()`)后尽快停止并保持业务幂等。
- 不要在 job 内于 shutdown drain 期间调用 `Start()`(会被拒绝并记录警告);需要重启请在外部调用。
