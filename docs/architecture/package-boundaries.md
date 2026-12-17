# 全仓包边界与代码体量治理设计

> 状态:设计确认 | 日期:2026-12-17
> 关联代码:全仓 `*.go` 与 `docs/architecture/`、`scripts/measure-packages.sh`
> 契约:[core-architecture.md](core-architecture.md)、[framework-overview.md](framework-overview.md)
> 取代:无 | 被取代:无

## 1. 现状基线

当前仓库有 54 个 Go package，生产代码约 36,577 行，测试代码约 36,876 行(T108 新增架构门禁测试前为 36,681 行)。Bootstrap 拆分完成后，组合根已不再是大包，剩余体量集中在能力包、可选驱动和少数内部工具包。

### 1.1 体量最大的 package

| 包 | 生产行数 | 文件数 | 主要组成 | 目标方向 |
|---|---:|---:|---|---|
| `queue` | 2829 | 15 | Queue 核心、retry、8 个驱动文件 | 公共 facade + contract + 可选驱动子包 |
| `filesystem` | 2761 | 17 | Storage 接口、local/memory、云上传 helpers、5 个云驱动 | 云上传引擎内部化 + 可选驱动子包 |
| `config` | 2603 | 21 | 类型定义、Viper defaults、section loader/store | 公共 facade + types + 内部 load/defaults/sections |
| `database` | 2024 | 11 | Manager、GORM、Scope、Repository、分页、迁移 | 迁移内部化、分页文件阶段化 |
| `cache` | 1841 | 8 | Cache 接口、选项、memory/redis/database/ristretto | 保持公共 facade，内部文件/辅助拆分 |
| `router` | 1600 | 13 | Router、RouteInfo、Context、分组、构建 | 保持核心包，路径/元数据内部辅助拆分 |
| `middleware` | 1229 | 12 | 每个文件一个中间件 | 已清晰，不拆 package |
| `apidoc` | 1182 | 3 | schema 反射、OpenAPI generator | `internal/schema` + `internal/openapi` |
| `util` | 1129 | 5 | 数字/字符串/时间/参数转换 | 包内再分文件，不拆公开 import 路径 |
| `auth` | 979 | 5 | JWT/HMAC/policy/RBAC | 保持单包，内部 access/refresh 文件可拆 |
| `session` | 937 | 2 | Manager + Session | 包内文件拆分 |
| `bootstrap/internal/reencrypt` | 900 | 4 | command/engine/journal/rollback | engine 阶段化 |
| `logger` | 887 | 8 | facade、sink、mask、ginadapter | 已清晰，不拆 |
| `crypt` | 884 | 4 | Cipher、scope、Encrypted、bcrypt | 已清晰，不拆 |
| `tracing` | 878 | 5 | facade、http/queue/gorm hooks | 已清晰，不拆 |
| `mail` | 857 | 10 | 核心 + 3 个可选云驱动 | 可选驱动子包 |
| `sms` | 763 | 9 | 核心 + 3 个可选云驱动 | 可选驱动子包 |
| `cron` | 679 | 1 | 调度、leader lease、stop | 包内文件拆分，不拆 package |
| `lease` | 601 | 1 | lease 原语与心跳/续约 | 包内文件拆分，不拆 package |

### 1.2 偏大的生产文件

`cron/scheduler.go`(679)、`apidoc/schema.go`(650)、`queue/rabbitmq.go`(619)、`router/router.go`(608)、`lease/lease.go`(601)、`session/manager.go`(558)、`filesystem/local.go`(557)、`database/pagination.go`(529)、`util/convert.go`(516)、`queue/database.go`(504)、`filesystem/helpers.go`(503)、`queue/redis.go`(492)、`config/section.go`(489)、`apidoc/openapi.go`(483)、`scaffold/scaffold.go`(473)、`cache/database.go`(460)、`websocket/manager.go`(441)、`notification/notification.go`(438)。

### 1.3 偏大的生产函数

| 位置 | 行数 | 处理方向 |
|---|---:|---|
| `config/defaults.go:8` `defaults` | 230 | 按配置域拆分 helper |
| `bootstrap/internal/reencrypt/engine.go:64` `runReencrypt` | 201 | 扫描/计算/事务/日志阶段拆分 |
| `view/render.go:93` `New` | 190 | 目录校验/模板加载/FuncMap/构造拆分 |
| `bootstrap/internal/reencrypt/rollback.go:17` | 155 | 批执行/记录匹配阶段化 |
| `scaffold/scaffold.go:162` `generateWithTemplate` | 131 | 路径归一化/模板遍历/写入阶段化 |
| `bootstrap/internal/assemble/messaging.go:20` | 130 | 子域 helper（保持顺序） |
| `apidoc/openapi.go:245` `operation` | 129 | 参数/DTO/响应构造拆分 |
| `queue/rocketmq.go:112` `Consume` | 122 | 消费循环/重试/ack-DLQ 拆分 |
| `mail/sendcloud.go:56` `Send` | 122 | 请求/发送/响应解析拆分 |
| `config/section_loader.go:85` | 115 | snapshot/section 合并阶段化 |
| `apidoc/schema.go:183` `structFields` | 109 | 递归反射 schema 拆分 |
| `database/pagination.go:115` `ListCursor` | 104 | cursor 解析/查询/结果构造拆分 |
| `httpclient/client.go:66` `New` | 103 | 默认值/transport/policy 组装拆分 |

### 1.4 依赖方向约束

- 高 fan-in 包:`config`(28 个包直接依赖)、`logger`(19)、`cache`(11)、`queue`(8)、`crypt`(8)、`router`(7)、`database`(7)。
- 高 fan-out 包:`bootstrap/internal/assemble`(28)、根包 `axon`(24)、`bootstrap/options`(21)、`router`(12)、`bootstrap/internal/cli`(12)、`bootstrap/internal/bootflow`(12)、`middleware`(10)。
- 结论:高 fan-in 包优先保持公开 import 路径，通过 facade/alias + 内部包拆实现；可选驱动和叶子领域优先拆；不能为了降低行数把公开类型拆成业务方难以使用的多层包。

## 2. 目标架构原则

1. **公开 facade 稳定**:`config`、`filesystem`、`queue`、`database`、`cache`、`router`、`mail`、`sms` 的 public package 保留;外部业务 import 与 `bootstrap.Options` 注入不改名。
2. **叶子类型/契约下沉**:需要被内部包和可选驱动共享的类型放进叶子包（如 `bootstrap/options` 的既有模式），public package 用 type alias/薄 wrapper 兼容。
3. **实现下沉**:可独立测试的机制放进 `internal/...` 或公开 contract 包，依赖只能单向:DAG，不允许反向 import public facade。
4. **不引入容器/反射注册**:沿用显式构造函数、显式装配顺序与 `Driver` 接口注入。
5. **按领域拆任务**:一个任务只处理一个包族或一个独立领域；每个任务单独提交、先补回归测试、保留行为断言。
6. **门禁可观测**:用 `scripts/measure-packages.sh` 记录行数、文件数、函数长度、package fan-in/fan-out；用编译/别名测试锁定公开 API。
7. **不按行数机械拆包**:`middleware`、`logger`、`crypt`、`tracing` 等职责清晰的小包不做无意义 package 拆分；大单文件可以包内拆文件。

## 3. 目标 package 布局

### 3.1 `config`

```text
config/                         # 公共 facade: Config(带方法/状态)+Load/Section/Env/aliases
config/types/                   # 全部分段配置值类型 + IsEnabled/Validate + 默认常量(public leaf)
config/internal/defaults/       # 按域注册 Viper defaults
config/internal/sections/       # 无类型 section snapshot/runtime/temp/watch store + CloneValue/TypeNeedsClone
config/internal/load/           # TOML snapshot/merge/normalize/expand/.env/Viper decode hooks
```

- T109 落地说明:`config/types` 承载全部纯配置值类型并通过别名保持 `config.AppConfig{...}` 等兼容;`config.Config` 根结构因带未导出显式日志标志、`sections` 状态指针和公开方法,以及泛型 `Section[T]` 是 public API,继续留在 public facade;`config/internal/load` 负责原始 TOML snapshot/合并/环境展开与 load 流程,`config/internal/sections` 负责 store/clone/watch;`defaults` 已拆为内部按域 helper。内部包只依赖 `config/types`/标准库/leaf,不能 import public `config` facade。
- `loadSectionsFromSnapshot` 的 `SectionSpec` 编排/环境路径校验因依赖 public 泛型接口保留在 facade,但所有原始 IO/merge/expand/store 机制均已在 internal。

### 3.2 `apidoc`

```text
apidoc/                         # 公共 API: Generate/Marshal 等 facade
apidoc/internal/schema/         # 反射 Struct/字段/类型映射
apidoc/internal/openapi/        # Operation/Response/Parameter/JSON 输出
```

- T110 已落地:`apidoc` 顶层只保留 `Generate/MarshalJSON/ScalarHTML` 与 `Options/Document/Operation/...` 类型别名;`internal/schema.Builder` 独立持有反射 schema 状态,`internal/openapi` 负责文档结构/operation 生成并把 `operation` 拆为 query、requestBody、fillResponses、applyOperationSecurity;公开 JSON 字段/顺序/错误行为不变,内部包不反向 import `apidoc`。
- `schema` 解析与 `openapi` 文档结构解耦，便于单独测试递归、循环引用、泛型/指针字段。

### 3.3 `view` / `scaffold` / `reencrypt`

- T111 已落地 `view`:保持单包，拆为 `loader.go`（目录校验、文件收集、FuncMap 合并、模板探测、共享/页面组装）、`funcs.go`（Request、builtins/ViteFuncs、URL 参数、method_field/asset）、`render.go`（Renderer/Render/RenderWith 与并发隔离）；`New` 从约 190 行缩减为阶段编排，公开 API 与错误语义不变。
- T112 已落地 `scaffold`:保持单包，拆为 `plan.go`（模板选择/框架解析/密钥数据/target 校验）、`render.go`（模板树遍历、dot- 重命名、内存渲染+gofmt、atomicWrite）、`metadata.go`（`.axon.json`/ReadMetadata）、`scaffold.go`（generateWithTemplate 事务编排与原子 commit/失败清理）；公开 `Generate`/`GenerateMinimal` 与生成物/metadata 语义不变。
- T113 已落地 `bootstrap/internal/reencrypt`:保持四个文件；`engine.go` 将运行拆为 `prepareReencryptRun`、`buildReencryptPending`、`applyReencryptBatch`(内部分 `writeBackupJournalBatch` + `updateReencryptRows`)、`reportReencryptFailure` 与汇总输出，保留 T95 pre-commit fsync/截断与 T100 尾部修复注入 seam；`rollback.go` 拆为 `rollbackBatch`/`rollbackEntry` 与 `readRollbackJournal`；错误文本、批/汇总输出与测试语义不变。

### 3.4 `database`

```text
database/                       # Manager/Scope/Repository/Model/public Migrator facade
database/internal/migrate/      # goose provider/dialect/lock/migrate status/fresh
database/pagination*.go         # 拆分页文件: cursor.go / offset.go / repository.go
```

- T114 已落地：`database/internal/migrate/{provider,runner,fresh}.go` 承载 goose provider/dialect/locker/status/rollback/fresh；公开 `database.Migrator`/`MigrationStatus` 使用类型别名保持字段与方法兼容；`AutoMigrate` 与 Scope/生产拒绝留在 public facade。
- 分页已拆为 `pagination_helpers.go`（共享常量/校验/schema）、`pagination_cursor.go`（keyset/cursor token/order）、`pagination_offset.go`（Query/List/ListResult）；`repository.go` 只保留 CRUD/transaction/DB；SQL 与泛型行为不变。
- `database/internal/migrate` 不反向 import public `database` facade。

### 3.5 `filesystem`

```text
filesystem/                     # public Storage/Options/Driver/Manager facade + aliases
filesystem/driver/              # 公共 driver contract/types(供可选驱动子包 import)
filesystem/internal/cloudupload/ # prepareCloudPut/uploadReader/multipart/checksum/ACL/SSE
filesystem/drivers/s3.go        # 可选驱动子包(独立 import + build tags)
filesystem/drivers/oss.go
filesystem/drivers/cos.go
filesystem/drivers/obs.go
filesystem/drivers/kodo.go
```

- T115 已落地上传引擎与 SDK driver 解耦：`filesystem/internal/cloudupload/{contract,plan,reader,multipart}.go` 承载选项/能力/错误、prepare/checksum、流式 size/checksum/cancel、分片重试/Abort；public `filesystem` 通过错误/常量/选项/能力别名与薄适配保持 API/err identity 兼容，`helpers.go` 只保留域名/HTTP transport/凭据/URL/TTL 等基础设施。
- T116 已落地 driver 边界:`filesystem/driver` 是公开叶子 contract(Storage/FileInfo/Driver/Options/Capabilities/错误别名,不依赖 public filesystem);`filesystem/drivers` 承载 s3/oss/cos/obs/kodo 子包文件与 build tags,`filesystem/internal/cloudutil` 承载共享云辅助;public `filesystem` 通过薄适配/type alias/`ErrNoCredentials`→memory 兜底保持 `S3Driver()` 等构造器、`Options.FilesystemDrivers`、能力矩阵与行为兼容;driver 不反向 import public filesystem。
- 保留 `Filesystem` 公开方法与 `With*` 选项；真实云凭据验收与 SDK HTTP mock 回归继续保留。

### 3.6 `queue`

```text
queue/                          # public Queue/Message/Options/Driver facade + aliases
queue/contract/                 # public leaf contract: Queue/Message/Options/Driver 等共享类型
queue/internal/retry/           # 重试/延迟/DLQ/offset 计算
queue/drivers/rocketmq.go       # 可选外部队列驱动子包
queue/drivers/rabbitmq.go
queue/drivers/nsq.go
```

- 核心 redis/database/sync/memory 驱动留在 queue 核心；外部队列驱动独立子包与细粒度 build tag。
- `queue` public package 保持 `Queue`/`Driver`/`Message` alias 与 custom driver 注入契约。
- T117 已落地 contract 与核心拆分：`queue/contract` 承载 Queue/Prober/Message/Handler/Publish/Consume Options/Driver/Deps/Outcome 与哨兵错误,`queue` 通过 type alias/wrapper 保持公开 API;`queue/internal/retry` 承载 Process/选项解析/消息 clone;Redis 拆出 delay/inflight,Database 拆出 worker/lease,核心文件达到门禁;公开 `queue`/custom driver 注入与 T96 Probe 语义不变。
- T118 已落地可选驱动边界:`queue/drivers` 承载 RocketMQ/RabbitMQ/NSQ 实现与细粒度 build tags,提供显式构造器并只依赖 `queue/contract`、`queue/internal/retry`、配置和 SDK,不反向 import public queue;无实例打开返回 `contract.ErrNoInstance`,public `NewWithDeps` 映射 memory fallback;`queue.RocketMQDriver()` 等公开构造器与默认自动注册兼容。

### 3.7 `mail` / `sms`

- T119 已落地 `mail`:公开 leaf contract `mail/driver`(Mailer/Message/Attachment/Driver),可选 aliyun/tencent/sendcloud 实现迁入 `mail/drivers` 并保留细粒度 build tags/显式构造器,共享校验/头编码/地址解析在 `mail/internal/mailutil`;public `mail` 保留类型别名、`New`/`CheckProduction`/log/smtp 核心与注册 wrapper,driver 不反向 import public mail。
- T120 已落地 `sms`:公开 leaf contract `sms/driver`(Sender/SendRequest/SendResult/PartialError/AllFailedError/Driver),可选 aliyun/tencent/huawei 实现迁入 `sms/drivers` 并保留细粒度 build tags/显式构造器,共享参数/结果 helper 在 `sms/internal/smsutil`;public `sms` 保留类型别名、`New`/`CheckProduction`/log 核心与注册 wrapper,driver 不反向 import public sms。
- log/smtp 保留核心包；aliyun/tencent/sendcloud 与 aliyun/tencent/huawei 按 driver tag 独立编译。
- 保留 `CheckProduction`、凭据校验、错误文案与 T90/T96 的验证边界。

### 3.8 `cache` / `router` / `middleware`

- T121 已落地 `cache`:高 fan-in 不拆公开 package/import 路径;`cache/internal/{codec,value,ttl}` 承载 gob 编码/深拷贝/TTL 归一,`options.go`/`result.go`/`legacy.go`/`database{,_read,_write,_lock}.go` 按职责拆分,保留全部导出入口及 legacy/ErrorAware/Fetch/GETDEL/AtomicLockStore/DistributedLockStore 语义。
- T122 已落地 `router`:高 fan-in 不拆公开 package;`router/internal/pathmatch` 承载路径规范化/参数填充,`router/internal/metadata` 承载资源命名/路径 helper;`router.go` 拆出 lifecycle/build,`route.go` 拆出 resource;`Router`/`RouteInfo`/`Context` 保留 public,路由物化顺序/Raw+Auth/group middleware/conflict/health/docs 语义不变。
- `middleware`:已经按中间件分文件，保持 package；只清理重复 helper，不为体量拆包。

### 3.9 其他高内聚单文件

- `cron`、`lease`、`session`、`notification`、`httpclient`、`websocket`:先保持 package 边界，按职责拆文件、拆长函数；不急于抽 subpackage。
- 根包 `axon`:保留 `Application` 作为唯一根类型；24 个 `app_*.go` 可合并为少量领域文件，不拆 package。

## 4. 迁移顺序与权限边界

### 阶段 A:低风险内部整理(T108–T113)

- 先建立度量脚本与 package gate。
- `config`、`apidoc`、`view`、`scaffold`、`reencrypt` 内部拆分；它们不改变外部 import 或 public 行为。

### 阶段 B:核心能力内部边界(T114–T116)

- `database` 迁移子系统与分页。
- `filesystem` 上传引擎与 driver contract。
- 先做内部 helper 与 facade，不改变 SDK 行为、能力矩阵和真实凭据测试。

### 阶段 C:可选驱动真正子包化(T117–T120)

- `filesystem`/`queue`/`mail`/`sms` 可选驱动子包与 contract。
- 保留 T99 的 build tags、默认完整行为、显式 `Options.*Drivers` 注入。
- 每个子包必须有自己的回归测试与依赖方向断言。

### 阶段 D:核心高 fan-in 包与文件治理(T121–T122)

- `cache`、`router` 只整理内部实现，不改公开 import 路径与导出 API。
- 后续可继续评估单文件包（cron/lease/session/notification/httpclient/websocket）按文件拆分，不强制合并到本阶段任务。

## 5. 门禁与验收基线

- `scripts/measure-packages.sh` 输出:
  - 每个 package 生产/测试行数、文件数；
  - 超大文件 Top N、超大函数 Top N；
  - 内部 package fan-in/fan-out；
  - `go list -deps ./bootstrap`、`./cmd` 等关键依赖数。
- 每个重构任务验收:
  - `go test ./... -count=1` 与相关包 `-race` 通过；
  - 公共 API 编译测试/生成项目构建通过；
  - 无反向 import/循环依赖；
  - 单函数不超过既定门禁（Bootstrap 内部沿用 240 行，其他目标文件≤500 行、新拆内部包单文件≤300 行）；
  - 行为断言不删除，只迁移/拆分。
- 目标完成后:
  - 每个公开 facade 不再承载大型算法/SDK 实现；
  - 可选 SDK 不进入 core tag 依赖图；
  - 任何新 `internal` package 都有独立单元测试或明确由公共集成测试覆盖。

## 6. 风险与边界

- **高 fan-in 包改公开路径风险高**:`config/cache/router` 采用 alias/facade，不直接 re-import 内外层。
- **驱动子包与 public 类型环依赖**:先抽 contract leaf，再移动 driver；禁止 driver import public facade。
- **选项/能力矩阵回归**:filesystem 的 ACL/SSE/Multipart/Streaming/Checksum、queue 的 Probe/Retry/DLQ/生产保护、mail/sms 的凭据校验必须有回归测试。
- **性能回退**:抽象只在构造期和边界层，不在请求/上传热路径增加全量复制或额外 goroutine。
- **过度拆分**:`middleware`、`logger`、`crypt`、`tracing` 等不做无意义 package 拆分；单文件拆分不等于 public subpackage。

## 7. T108 度量脚本与门禁基线

度量脚本:[`scripts/measure-packages.sh`](../../scripts/measure-packages.sh)。脚本输出仓库 package/生产/测试总行数、每个 package 的生产/测试行数与文件数、Top 生产文件、>=100 行生产函数、内部 package fan-in/fan-out、关键依赖数。

T108 基线(当前仓库):

| 指标 | 基线值 |
|---|---:|
| Go package 数 | 54 |
| 生产代码行数 | 36,577 |
| 测试代码行数 | 36,876(含 T108 门禁测试) |
| 最大生产文件 | `cron/scheduler.go` 679 行 |
| 最大生产函数 | `config/defaults.go:8` `defaults` 230 行 |
| fan-in 最高 | `config` 28、`logger` 19、`cache` 11 |
| fan-out 最高 | `bootstrap/internal/assemble` 28、根包 24、`bootstrap/options` 21 |
| `go list -deps ./minimal` | 382 |
| `go list -deps ./bootstrap` | 985 |
| `go list -deps ./bootstrap/options` | 827 |
| `go list -deps ./cmd` | 993 |

自动化门禁由根包 `package_boundaries_test.go` 固化:

1. **内部包反向依赖门禁**:任何 `.../internal/...` package 的依赖中不得出现其父公开 facade(如 `bootstrap/internal/*` 不得 import `bootstrap`,`config/internal/*` 不得 import `config`)。
2. **核心能力独立门禁**:`config/logger/database/cache/queue/filesystem/router/middleware/.../minimal` 与根包能力不得依赖 `bootstrap` 或 `bootstrap/*`。
3. **core tag 驱动门禁**:`go list -tags axon_core -deps ./filesystem ./sms ./mail ./queue` 不得包含 aliyun/tencent/huawei/minio/qiniu/rocketmq/nsqio/amqp091 等可选 SDK。
4. **规模基线硬门禁(T108)**:生产单文件 ≤700 行、生产单函数 ≤240 行;新拆内部包目标单文件 ≤300 行;后续每个 T109-T122 任务完成时将门槛向目标收紧(最终目标生产单文件 ≤500 行、单函数 ≤160 行),不能通过跳过扫描或扩大全局阈值规避。
5. 既有 `bootstrap/deps_test.go` 的 facade import allowlist、内部包反向 import 与单文件/单函数门禁继续保留。
