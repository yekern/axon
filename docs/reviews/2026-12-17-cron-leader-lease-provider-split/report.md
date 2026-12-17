# 定时任务防重与模板 ServiceProvider 拆分快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联代码:`cron/`、`scaffold/templates/app/`、`scaffold/templates/make/provider.go.tmpl`、`scaffold/templates/config.toml.tmpl`、`scaffold/{scaffold_test.go,make_test.go}`
> 契约:[cron.md](../../architecture/cron.md)、[scaffold.md](../../architecture/scaffold.md)
> 取代:无|被取代:无
> 前序快照:[2026-12-17-hardening-review/report.md](../2026-12-17-hardening-review/report.md)(只读)

> 快照只读:本文件记录 cron 多实例防重语义升级与脚手架 ServiceProvider 拆分。

## 1. 定时任务多实例防重

### 问题

原实现每次触发时 `Acquire` 任务锁、任务结束立即 `Release`:

- 可防止两台机器同时执行(重叠),但不能防止**短任务**在实例 A 运行并释放后,实例 B 因调度/时钟略有偏移(即使几毫秒后)再次抢到锁并重复执行同一调度周期。
- 锁丢失时旧 job 仍继续运行,另一实例接管后可能重叠执行。
- 生产环境用 `memory/ristretto` cache 时只有单实例锁;生成项目默认 `app.env=local` + `cache.driver=memory`,直接双机部署且未改生产配置时会重复执行。

### 修复(leader lease)

- `lock_ttl > 0` 时,每个任务名在 cache 中持有**跨调度周期**的 leader 租约 `cron:lock:<name>`;只有 leader 实例执行任务,同一任务在本地也有 in-flight 守卫,避免同实例重叠。
- 租约在后台每 `lock_ttl/3` 续期;任务运行时间可超过 `lock_ttl`(续期不依赖任务返回);`lock_ttl` 变为故障接管窗口。
- `Stop()` 取消运行中 job ctx、等待任务完成后再释放 leader 租约(优雅交接);持有者崩溃后租约过期,其它实例下一调度点接管。
- 丢失租约(续租返回 false)时立即取消当前 job 的 context 并记录告警;下一调度点可重新竞选。
- 两台机器部署要求:`app.env=production`、共享 `[cache] driver=redis`(或 database,同一后端)且 `[cron] enabled=true`、`lock_ttl>0`;生产 + 单实例 cache 启动即报错。业务任务仍应幂等,以覆盖网络分区等租约极限场景。
- 生成项目 `config.toml` 的 `cron.lock_ttl` 注释同步更新;`[cors].allowed_methods` 补 `PATCH`。

### 测试

- `cron/scheduler_test.go:TestLock`:第一个实例短任务结束后仍持有 leader 租约,第二个实例的偏移触发不会重复执行;第一个实例 `Stop()` 后第二个实例才接管。
- `TestRenew`、`TestRelease`、`PanicRecover`、`StopCancelsJobContext` 适配 leader lease 并清理租约。
- `go test -race ./cron -count=1` 通过。

## 2. 模板 ServiceProvider 拆分

### 结构

- 框架内核仍是 `bootstrap.Bootstrap`(内置 DB/Redis/cache/JWT/queue/cron 等按依赖序装配);模板不新增容器、两阶段或第二个 Kernel。
- 生成项目 `app/providers.go`:
  - 定义 `ServiceProvider interface { Register(app *axon.Application) error }`;
  - `providerList(...)` 把 ServiceProvider 适配为框架的 `[]axon.Provider`,保持显式、顺序确定;
  - `Providers` 聚合 `AppServiceProvider{}` / `RouteServiceProvider{}` / `EventServiceProvider{}` / `CronServiceProvider{}`;
  - `Commands` 保持 `[]axon.CommandProvider`;`Middleware()` 保持独立显式列表。
- 按领域拆分文件:
  - `app/provider_app.go`:`AppServiceProvider`(注入 starter seeder DB);
  - `app/provider_routes.go`:`RouteServiceProvider`(业务中间件 + `routes.Register`);
  - `app/provider_events.go`:`EventServiceProvider`(事件构造器 + 监听器绑定);
  - `app/provider_cron.go`:`CronServiceProvider`(`tasks.Apply(app.Cron())`)。
- 自定义 provider:`axon make provider Foo` 生成 `FooServiceProvider`(`Register` 方法),把 `FooServiceProvider{}` 加入 `app/providers.go` 的 `providerList(...)` 即生效。
- 只在 `app/providers.go` 做 registry 类包的 blank import(`database/factories`、`internal/policies`)。

### 取舍

- 拆分提升可读性与扩展点,但不会显著减少代码行数;避免为了“像 Laravel”引入容器/Register-Boot 两阶段(与框架扁平装配目标冲突)。
- 新增 provider 明确进有序列表,不采用 `init` 自动注册 Provider(避免隐藏顺序/全局副作用)。registry 数据(events/listeners/tasks/policies/factories/seeders)继续沿用现有 `init` 约定。

### 验收

- `go test ./scaffold ./cron -count=1` 通过;`scaffold_test` 校验新 provider 文件与聚合内容;`make_test` 校验生成的 `ServiceProvider` 骨架。
- 实际 `axon new example.com/providercheck` 生成项目 + replace 本地模块 + `go mod tidy && go build ./... && go run . routes:list` 通过。
- 既有 `go build ./...`/`go vet ./...`/`go test ./...`/`go test -race ./...` 保持通过(本轮最终验证见下)。

## 3. 最终验收

| 验收项 | 命令 | 结果 |
|---|---|---|
| 构建 | `go build ./...` | 通过 |
| 静态检查 | `go vet ./...` | 通过 |
| 全量单测 | `go test ./...` | 35 个包全部通过 |
| 全量竞态 | `go test -race ./...` | 35 个包全部通过 |
| 变更包竞态(非缓存) | `go test -race ./cron ./scaffold ./bootstrap ./event ./queue ./database ./filesystem ./mail ./middleware ./httpclient -count=1` | 通过 |
| 生成项目编译/路由 | `axon new example.com/providercheck` + replace + `go mod tidy && go build ./... && go run . routes:list` | 通过 |
