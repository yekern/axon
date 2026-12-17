# 启动装配（bootstrap）拆分设计

> 状态：设计确认 | 日期：2026-12-17
> 关联代码：`bootstrap/`、`cmd/`、`minimal/`、`app*.go`
> 契约：[core-architecture.md](core-architecture.md)、[framework-overview.md](framework-overview.md)
> 取代：无 | 被取代：无

## 1. 现状与问题

当前 `bootstrap` 包共约 8522 行，其中生产代码约 3202 行、测试约 5320 行。文件与职责高度混合：

| 文件 | 行数 | 当前内容 |
|---|---:|---|
| `bootstrap/bootstrap.go` | 1484 | 生命周期全局状态、启动流程、全量/minimal 装配、Router 装配、健康检查、配置校验、静态文件服务 |
| `bootstrap/reencrypt.go` | 720 | Cobra 命令、重加密批量事务、JSONL 备份、rollback |
| `bootstrap/options.go` | 99 | 公共启动配置 |
| `bootstrap/run.go` / `migrate.go` / `seed.go` / `serve.go` / `apidocs.go` / `keygen.go` / `routes.go` | 约 700 | 全部内建 CLI 与运行时命令 |
| `bootstrap_test.go` | 1763 | 多类行为测试混在一个文件 |

主要复杂度不是算法本身，而是职责和依赖边界：

1. `bootstrap.go` 同时承担组合根、进程级生命周期注册表、Router wire、配置安全校验和静态文件服务；
2. `bootstrapWithProfile`（293 行）和 `assemble`（412 行）是长顺序流程，Options、错误清理、close hook 注册交织；
3. `reencrypt` 是独立的加密迁移工具，却与启动装配共用包和测试；
4. 生命周期状态以多个包级全局变量存在，锁与所有权关系隐含在实现中；
5. CLI 命令与公共 `bootstrap.Run/NewRootCommand` 及装配 profile 相互耦合；
6. 测试按历史任务追加，文件大但边界不清，后续优化难以确认影响面。

## 2. 目标与非目标

### 目标

- 保留 `bootstrap` 作为唯一的**公共 facade**，公开 API 不变；
- 按职责拆分内部包，形成单向、可验证的依赖 DAG；
- 让每个包只拥有一类变化原因：生命周期、配置校验、能力装配、HTTP wire、启动流程、CLI、重加密工具；
- 保留显式、可读的启动顺序和 LIFO close hook，不引入 DI 容器、服务定位器或隐式反射装配；
- 让每个阶段都能独立提交、独立测试、可回滚，后续优化有明确边界。

### 非目标

- 不改变 `Bootstrap`、`Options`、`Run`、`NewRootCommand`、`OnClose`、`RegisterProbe`、`RunCloseHooks`、`RunProbes` 的对外语义；
- 不改变各能力构造顺序、Options 覆盖优先级、失败回滚和多 Application 所有权契约；
- 不把能力包合并进 `bootstrap`，也不让内部包反向 import 公共 `bootstrap`；
- 不重写 Router、最小运行时 `minimal` 或各能力驱动；
- 不为了“看起来更面向对象”加入容器式抽象。

## 3. 目标目录结构

```text
bootstrap/
├── bootstrap.go                 # 公共 facade: Bootstrap / BootstrapMinimal 等
├── lifecycle.go                 # 公共兼容 shim: OnClose / RegisterProbe / RunCloseHooks / RunProbes
├── run.go                       # 公共 facade: Run / NewRootCommand
├── options/
│   └── options.go               # Options 定义（bootstrap.Options 为类型别名）
├── internal/
│   ├── bootflow/
│   │   ├── flow.go              # profile 调度、启动顺序、失败回滚
│   │   ├── config_load.go       # 配置加载/Configure/ConfigSections
│   │   ├── logger_trace.go      # per-App logger/tracing 实例安装与关闭
│   │   ├── providers.go         # provider 执行、Seal、路由 materialize
│   │   └── flow_test.go
│   ├── runtime/
│   │   ├── registry.go          # active app/epoch/boot lock/fallback lifecycle
│   │   ├── serving.go           # serving app 与 Gin mode 冲突
│   │   ├── shims.go             # 包级兼容 shim 委托
│   │   └── runtime_test.go
│   ├── configcheck/
│   │   ├── validate.go          # validateConfig / trusted proxies / API docs 配置校验
│   │   └── validate_test.go
│   ├── assemble/
│   │   ├── assemble.go          # assembler 入口、公共结果 struct、关闭注册约定
│   │   ├── cipher_cookie.go     # cipher/cookie
│   │   ├── database_redis.go    # database/redis/cache
│   │   ├── auth.go              # jwt/authorizer/filesystem
│   │   ├── http_queue.go        # HTTP client/queue/event
│   │   ├── messaging.go         # i18n/validator/captcha/sms/mail/session/view
│   │   ├── realtime.go          # websocket/notifier
│   │   ├── minimal.go           # minimal profile 装配
│   │   └── assemble_test.go
│   ├── routerwire/
│   │   ├── router.go            # createRouter / finalizeRouter / middleware 顺序
│   │   ├── routes.go            # validateRoutes / route materialization
│   │   ├── health.go            # /healthz /readyz 与 probes
│   │   ├── static.go            # staticHandler / path root 校验
│   │   ├── apidocs.go           # OpenAPI runtime 注册
│   │   └── routerwire_test.go
│   ├── cli/
│   │   ├── root.go              # NewRootCommand/Run 与 lazy boot 包装
│   │   ├── boot.go              # CLI boot 参数与一次性 boot
│   │   ├── serve.go             # serve 与优雅关闭
│   │   ├── migrate.go           # migrate/migrate:* 
│   │   ├── seed.go              # seed
│   │   ├── keygen.go            # key:generate
│   │   ├── routes.go            # routes:list
│   │   ├── command_teardown.go  # 业务 command teardown 包装
│   │   └── cli_test.go
│   └── reencrypt/
│       ├── command.go           # Cobra 参数与生产保护
│       ├── engine.go            # 批量重加密、事务、journal 补偿
│       ├── journal.go           # JSONL 编码/截断/Reporter
│       ├── rollback.go          # rollback 校验与执行
│       └── *_test.go
```

说明：`bootstrap/reencrypt.go` 不再存在；`bootstrap/internal/assemble` 内可以保留较长的单阶段业务块，但必须通过阶段方法分隔，不再出现 400 行以上的单函数。

## 4. 包职责与依赖方向

```text
cmd
 └── bootstrap (public facade)
      ├── options (public type definition)
      ├── internal/bootflow
      │    ├── internal/runtime
      │    ├── internal/configcheck
      │    ├── internal/assemble ──> options + root axon + ability packages
      │    └── internal/routerwire ──> root axon + router/middleware/apidocs
      ├── internal/runtime
      ├── internal/cli
      │    ├── internal/runtime
      │    └── internal/reencrypt
      └── internal/reencrypt
```

强约束：

- `bootstrap` 是 facade，不承载业务装配逻辑；
- 所有 `bootstrap/internal/*` 包禁止 import `github.com/yekern/axon/bootstrap`，避免循环；
- `bootstrap/options` 不 import `bootstrap`，也不 import 任何 `internal/*`；
- `internal/reencrypt` 不 import `bootstrap`、`internal/cli` 或 `internal/bootflow`；
- `internal/runtime` 只依赖 root `axon`、`gin`、`logger` 和标准库，不依赖能力装配包；
- `internal/routerwire` 不依赖 `internal/assemble`；装配结果通过小型值结构传递；
- 每个内部包提供独立单元测试；公共 `bootstrap` 只保留 facade/公开契约测试。

## 5. 公共 API 与 Options 兼容

`bootstrap.Options` 迁移到 `bootstrap/options.Options` 后，公共包使用类型别名保持源码兼容：

```go
package bootstrap

import bootoptions "github.com/yekern/axon/bootstrap/options"

type Options = bootoptions.Options
```

保留以下公开入口及行为：

- `Bootstrap(opts Options) (*axon.Application, error)`
- `Run(opts Options) error`
- `NewRootCommand(opts Options) (*cobra.Command, error)`
- `OnClose(fn func())`
- `RegisterProbe(name string, fn func() error)`
- `RunCloseHooks()`
- `RunProbes() map[string]error`

内部包不依赖公共包的类型；`bootstrap.Run/NewRootCommand` 通过 CLI `Params`/回调注入 boot 函数，而不是让 `internal/cli` import `bootstrap`。

## 6. 关键契约

### 6.1 启动顺序

保持现有顺序不变：

1. 配置加载、环境 preset、`Configure`、ConfigSections；
2. 应用作用域（location/id strategy/snowflake node）；
3. logger instance 安装、tracing instance 安装；
4. Router 骨架和固定中间件顺序；
5. 能力装配（database → redis → cache → auth → filesystem → httpclient → queue/event → i18n/validator/captcha/sms/mail/session/view → cron/websocket/notifier）；
6. `SealCore` → Providers → 路由 materialize → `Seal`；
7. 失败时按既有全局 epoch 所有权恢复快照，不覆盖更新的 Application。

### 6.2 Close hook 与资源所有权

- 能力在构造时注册自己的 close hook，按 LIFO 关闭；
- logger/tracing 的 per-Application 实例只关闭自身 sink/provider；
- Options 注入的资源与默认构造资源遵守既有关闭策略，不重复关闭、不关闭其他 Application；
- `runtime` 包只管理 Application 注册/回滚/Gin serving，不代替各能力管理资源。

### 6.3 Runtime 全局状态

`runtime` 包统一封装：

- 启动串行锁 `bootMu`；
- 全局 epoch 与 ownership 检查；
- active Application 指针与 fallback lifecycle；
- serving Application 的 Gin mode 冲突检测；
- 包级 shim 的目标选择（活跃/最近启动/已关闭过滤）。

禁止在 `bootstrap.go`、`bootflow`、`cli` 中重新引入新的包级全局锁或 registry 变量。

### 6.4 Router wire 边界

- `routerwire` 只负责创建 Router、固定中间件顺序、auth/perm 工厂注入、WebSocket/i18n/validator/service injector、健康探针、API docs runtime、静态文件；
- 不创建 database/redis/queue/mail/sms 等能力；
- `finalizeRouter` 所需的装配默认 orchestration（dispatcher/notifier）通过显式小型接口/参数传入；
- `validateRoutes`、静态路径 root-safe 校验仍由 Router wire 层拥有。

### 6.5 CLI 边界

- `internal/cli` 只做 Cobra 命令树、flag、lazy boot 和 teardown 包装；
- `cli.Params` 接收:
  - 公共名称/版本/配置路径；
  - `Commands []axon.CommandProvider`；
  - `BootFull` / `BootMinimal` 回调；
  - `Shutdown` 回调；
- `internal/cli` 不 import `internal/bootflow` 和公共 `bootstrap`，保持命令层可独立测试；
- `reencrypt` 作为独立内部域通过 `reencrypt.NewCommand(boot)` 注册。

### 6.6 Reencrypt 边界

- `internal/reencrypt` 持有全部命令/事务/journal/rollback 逻辑；
- 保留 T95 的 pre-commit fsync、失败截断、production `--force`、rollback 校验语义；
- `bootstrap` 与 CLI 只做 thin wiring，不重复实现加密或 SQL 逻辑。

## 7. 迁移阶段与任务映射

拆分按依赖顺序执行，每个任务独立提交：

| 任务 | 目标 | 主要产物 | 退出条件 |
|---|---|---|---|
| T101 | 公共 Options 与 facade 基线 | `bootstrap/options`、公共 API 兼容测试、本文档 | 类型别名兼容，行为不变 |
| T102 | 生命周期 runtime 边界 | `internal/runtime`、公共 shim 委托 | 并发/Gin mode/多应用测试全绿 |
| T103 | 配置校验与 Router wire 边界 | `internal/configcheck`、`internal/routerwire` | Router/健康/静态/API docs 行为不变 |
| T104 | 能力装配阶段化 | `internal/assemble` 阶段方法、minimal 装配 | 装配顺序/关闭/Options 覆盖全绿 |
| T105 | 启动流程 facade 化 | `internal/bootflow`、`bootstrap.go` 薄化 | 失败回滚/logger/tracing/多应用回归全绿 |
| T106 | CLI 与 reencrypt 独立 | `internal/cli`、`internal/reencrypt` | CLI 命令、teardown、reencrypt 全绿 |
| T107 | 测试分层、依赖门禁与文档收口 | 测试拆文件、依赖图断言、文档/度量 | 公共 API 不变、复杂度指标达标 |

## 8. 验收与复杂度门禁

- 功能验收：`go test ./... -count=1`、`go test -race ./... -count=1`（按阶段先跑相关包，最终全量）；
- 生成项目验收：`axon new` 默认与 `--minimal` 模板独立 `go mod tidy && go build ./... && go test ./...`；
- 依赖验收：内部包禁止 import 公共 `bootstrap`；`bootstrap` facade 仅依赖内部包和必要公共包；
- 文件规模目标：
  - `bootstrap/bootstrap.go` 不承载装配/路由/校验，目标 < 250 行；
  - 单个能力装配阶段文件建议 < 300 行；
  - `internal/reencrypt` 内单文件建议 < 300 行；
  - 单个生产函数避免再次出现 400 行级顺序流程；
- 测试分层：公共 facade/契约测试与内部包行为测试分离，不再新增无边界巨型测试文件；
- 度量：记录拆分前后 `wc -l`、`go list -deps ./bootstrap` 和 `go list -deps ./cmd` 依赖变化。

## 9. 风险与缓解

| 风险 | 缓解 |
|---|---|
| internal 包反向依赖公共包导致 import cycle | 先建包契约/类型测试；依赖图断言在 T101 起生效 |
| `Options` 字段迁移破坏外部 composite literal | 使用类型别名保持 `bootstrap.Options` 字段与赋值兼容；编译/示例/生成项目测试覆盖 |
| 装配顺序或 close hook 被拆分改变 | 每个阶段保留原顺序与 LIFO 注册点；失败回滚/多应用测试作为回归门禁 |
| CLI lazy boot/teardown 语义被破坏 | `cli.Params` 保留 boot 回调/afterLoad/shutdown 契约；迁移/seed/业务 command 测试覆盖 |
| 测试拆分掩盖回归 | 任务内同步迁移对应测试，不删除断言；公共 facade 测试保留外部视角 |
| 过度抽象 | 坚持显式函数/值结构，不引入容器、隐式注册或反射注入 |

## 10. T101 基线与当前度量

度量脚本：[`scripts/measure-bootstrap.sh`](../../scripts/measure-bootstrap.sh)。拆分前基线为 T101 前的提交 `7552bde`；T101 只抽离 Options 类型定义并新增 facade 兼容测试，没有移动启动逻辑：

| 指标 | T101 前 | T101 后 |
|---|---:|---:|
| bootstrap 根包总行数 | 8522 | 8471 |
| 根包生产代码行数（非测试） | 3202 | 3112 |
| 根包测试行数 | 5320 | 5359（新增 facade 兼容测试） |
| `bootstrap/bootstrap.go` | 1484 | 1484 |
| `bootstrap/reencrypt.go` | 720 | 720 |
| `bootstrap/bootstrap_test.go` | 1763 | 1763 |
| `bootstrap/options/options.go` | — | 101 |
| `go list -deps ./bootstrap` | 977 | 978（新增 options 包） |
| `go list -deps ./cmd` | 985 | 986 |

T101 兼容性约束已由 `bootstrap/facade_compat_test.go` 锁定：`bootstrap.Options` 与 `bootstrap/options.Options` 类型恒等，`Bootstrap/Run/NewRootCommand/OnClose/RegisterProbe/RunCloseHooks/RunProbes` 公开签名不变。后续 T102-T107 的目标是让 `bootstrap.go` 从 1484 行逐阶段降到 facade 规模（目标 < 250 行），并让 `bootstrap/internal/*` 成为可独立测试、不可反向 import 公共 `bootstrap` 的边界。

### T102 后增量度量

T102 将 boot 串行锁、global epoch/ownership、active Application、fallback lifecycle、package shim 目标选择、serving Application/Gin mode 冲突检测迁移到 `bootstrap/internal/runtime`；公共 `bootstrap` 只保留 `bootstrap/lifecycle.go` 的薄委托。

| 指标 | T101 后 | T102 后 |
|---|---:|---:|
| bootstrap 根包总行数 | 8471 | 8280 |
| 根包生产代码行数 | 3112 | 2976 |
| 根包测试行数 | 5359 | 5304 |
| `bootstrap/bootstrap.go` | 1484 | 1315 |
| `bootstrap/internal/runtime` 生产代码 | — | 200（registry 151 + serving 49） |
| `bootstrap/lifecycle.go` | — | 32 |
| `go list -deps ./bootstrap` | 978 | 979 |
| `go list -deps ./cmd` | 986 | 987 |

公共 shim `OnClose/RegisterProbe/RunCloseHooks/RunProbes` 保持原签名；`serve` 的 Gin mode 冲突边界由 `runtime.BeginServing` 负责，runtime 包不反向 import public `bootstrap`。

### T103 后增量度量

T103 将配置安全校验迁入 `bootstrap/internal/configcheck`，将 Router 创建/最终化、固定中间件顺序、路由校验、健康检查、静态文件 root-safe handler 与 API docs runtime 迁入 `bootstrap/internal/routerwire`；`bootstrap/apidocs.go` 暂只保留 `docs:generate` CLI 包装（T106 继续迁移）。

| 指标 | T102 后 | T103 后 |
|---|---:|---:|
| bootstrap 根包总行数 | 8280 | 7778 |
| 根包生产代码行数 | 2976 | 2473 |
| 根包测试行数 | 5304 | 5305 |
| `bootstrap/bootstrap.go` | 1315 | 954 |
| `bootstrap/internal` 包数 | 1 | 3 |
| `bootstrap/internal/configcheck` 生产代码 | — | 182 |
| `bootstrap/internal/routerwire` 生产代码 | — | 377（router 187 + apidocs 105 + static 85） |
| `go list -deps ./bootstrap` | 979 | 981 |
| `go list -deps ./cmd` | 987 | 989 |

边界约束：`internal/configcheck` 只依赖 config/sms/mail 校验接口；`internal/routerwire` 只依赖 root `axon`、router/middleware/apidocs/logger/tracing 等 HTTP 相关包，不依赖 `internal/assemble`，也不反向 import 公共 `bootstrap`。Router wire 所需的 rate-limiter 由小型 `routerwire.Defaults` 值结构显式传入。

### T104 后增量度量

T104 将 412 行 `assemble` 和 `assembleMinimal` 迁入 `bootstrap/internal/assemble`，按 `setupCipherCookie` / `setupDatabaseRedisCache` / `setupAuthFilesystem` / `setupHTTPQueueEvent` / `setupMessaging` / `setupRealtime` 六阶段固定顺序执行；`Assembler.Run()` 返回显式 `Result{Defaults}`，`Minimal` 单独位于 `minimal.go`。原 `assembledDefaults`/`sameInstance`/`closeCacheBackend` 及全部能力装配代码从 `bootstrap` 根包移除。

| 指标 | T103 后 | T104 后 |
|---|---:|---:|
| bootstrap 根包总行数 | 7778 | 7250 |
| 根包生产代码行数 | 2473 | 1945 |
| 根包测试行数 | 5305 | 5305 |
| `bootstrap/bootstrap.go` | 954 | 426 |
| `bootstrap/internal` 包数 | 3 | 4 |
| `bootstrap/internal/assemble` 生产代码 | — | 691（9 个文件，最大单文件 149 行） |
| `go list -deps ./bootstrap` | 981 | 982 |
| `go list -deps ./cmd` | 989 | 990 |

装配语义保持：Options 注入跳过默认构造、资源 close hook 注册时机与 LIFO 顺序、queue tracing 包裹时机、event dispatcher/notifier 默认对象识别与 provider 后重绑均由 `Result.Defaults` 显式传递；`bootstrapWithProfile` 仍保留启动编排与回滚（T105 继续迁移到 `internal/bootflow`）。

### T105 后增量度量

T105 将 `bootstrapWithProfile` / `bootProfile` / `applyEnv` / `registerProbes` 迁入 `bootstrap/internal/bootflow`，按 `flow.go` 编排（profile、runtime 激活、失败回滚、日志/追踪实例、assemble/routerwire、Providers、Seal）并拆出 `config_load.go`、`logger_trace.go`、`providers.go`、`probes.go`；公共 `bootstrap.go` 只保留 `Bootstrap` 与 `bootstrapMinimal` 两个 facade 委托。

| 指标 | T104 后 | T105 后 |
|---|---:|---:|
| bootstrap 根包总行数 | 7250 | 6849 |
| 根包生产代码行数 | 1945 | 1544 |
| 根包测试行数 | 5305 | 5305 |
| `bootstrap/bootstrap.go` | 426 | 25 |
| `bootstrap/internal` 包数 | 4 | 5 |
| `bootstrap/internal/bootflow` 生产代码 | — | 505（5 个文件，最大 flow.go 247 行） |
| `go list -deps ./bootstrap` | 982 | 983 |
| `go list -deps ./cmd` | 990 | 991 |

`bootflow` 保留原有启动步骤、配置/Configure 顺序、logger/tracing per-Application 安装与失败回滚、全局 epoch 所有权检查、minimal/full profile 分支、Providers/Seal/路由 materialize 错误包装；不反向 import 公共 `bootstrap`。

### T106 后增量度量

T106 将全部内建 CLI 命令、lazy boot、afterLoad、teardown 与 serve 生命周期迁入 `bootstrap/internal/cli`(通过显式 `Params`/Boot 回调注入,不 import public `bootstrap` 或 `internal/bootflow`),将 `crypt:reencrypt` 完整拆入 `bootstrap/internal/reencrypt`(command/engine/journal/rollback 四文件);公共 `bootstrap.Run/NewRootCommand` 只保留 facade 委托,`bootstrap` 根包不再包含 CLI/批量事务/rollback/journal 实现。

| 指标 | T105 后 | T106 后 |
|---|---:|---:|
| bootstrap 根包总行数 | 6849 | 4418 |
| 根包生产代码行数 | 1544 | 111 |
| 根包测试行数 | 5305 | 4307 |
| `bootstrap/bootstrap.go` | 25 | 25 |
| `bootstrap/run.go` | - | 52 |
| `bootstrap/lifecycle.go` | 25 | 25 |
| `bootstrap/internal` 包数 | 5 | 7 |
| `bootstrap/internal/cli` 生产代码 | - | 784(7 文件,最大 migrate.go 229 行) |
| `bootstrap/internal/cli` 测试代码 | - | 644(run_test 392 + shutdown_test 252) |
| `bootstrap/internal/reencrypt` 生产代码 | - | 786(4 文件,最大 engine.go 256 行) |
| `bootstrap/internal/reencrypt` 测试代码 | - | 405 |
| `go list -deps ./bootstrap` | 983 | 985 |
| `go list -deps ./cmd` | 991 | 993 |

边界约束:`bootstrap/internal/cli` 与 `bootstrap/internal/reencrypt` 不反向 import public `bootstrap` 或 `internal/bootflow`;CLI 的 App 启动、配置覆盖与关闭通过 `Params.Boot`/`Shutdown` 和 `config` 回调注入。

### T107 测试分层、依赖门禁与最终度量

T107 完成收口:删除无调用的 `bootstrapMinimal` facade helper;将根包测试按职责拆分为 `bootstrap_test.go`(基础/helper)、`bootstrap_features_test.go`、`bootstrap_production_test.go`、`bootstrap_lifecycle_test.go`、`followup_test.go`、`rate_limit_test.go` 等角色文件;补充 `assemble/helpers_test.go` 与 `bootflow/flow_test.go` 让每个内部包都有独立测试入口;新增 `bootstrap/deps_test.go` 固化架构门禁。

| 指标 | T106 后 | T107 后 |
|---|---:|---:|
| bootstrap 根包总行数 | 4418 | 4639 |
| 根包生产代码行数 | 111 | 105 |
| 根包测试行数 | 4307 | 4534 |
| `bootstrap/bootstrap.go` | 25 | 19 |
| `bootstrap/run.go` | 52 | 52 |
| `bootstrap/lifecycle.go` | 25 | 25 |
| `bootstrap/options.go` | 9 | 9 |
| `bootstrap/options/options.go` | 101 | 101 |
| `bootstrap/internal` 包数 | 7 | 7 |
| 根包最大测试文件 | 1763 | 641 |
| 单文件生产代码最大行数 | 256 | 256(internal/reencrypt/engine.go) |
| 单函数生产代码最大行数 | 226 | 226(internal/reencrypt/rollback.go) |
| `go list -deps ./bootstrap` | 985 | 985 |
| `go list -deps ./cmd` | 993 | 993 |

自动化架构门禁(`bootstrap/deps_test.go`):

- 所有 `bootstrap/internal/*` 禁止反向 import public `bootstrap`;除 `bootflow` 自身外禁止 import `internal/bootflow`。
- public `bootstrap` facade 直接 import 仅允许 `axon`、`bootstrap/options`、`bootstrap/internal/{bootflow,cli,runtime}`、`config`、`cobra`;不得直接引入能力包。
- 根包生产单文件 ≤150 行;内部生产单文件 ≤300 行;生产函数 ≤240 行;根包测试单文件 ≤700 行。
- 所有内部包均有独立测试入口:`assemble`/`bootflow` 补齐 helper/failure 测试,`runtime`/`configcheck`/`routerwire`/`cli`/`reencrypt` 保持各自测试。
- 最终验证:`go test ./... -count=1`、`go test -race ./... -count=1`、`go vet ./...`、`go build ./...`、`go build -tags axon_core ./...`、`go test ./bootstrap/... -count=1` 全绿。
