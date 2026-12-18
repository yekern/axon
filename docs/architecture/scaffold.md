# 脚手架生成器（`axon new` + `axon make`）

> 状态：已确认｜日期：2026-12-17
> 关联代码：`scaffold/{scaffold.go,plan.go,render.go,metadata.go,make.go,names.go}`、`cmd/new.go`、`cmd/make.go`
> 契约：[framework-overview.md](framework-overview.md)
> 取代：无｜被取代：无

## 1. 需求

`axon new <module-path>` 从内嵌模板生成标准业务项目骨架：替换 module 名/应用名，产出 `main.go`、`config.toml`、`.env.example`、`go.mod`、`README.md`、业务 Provider/路由/命令/示例文件。生成的项目不复制框架代码，只 `import "github.com/yekern/axon"`，业务专注 Provider + 路由 + 服务三层；模板需要直观展示各能力如何接线和使用。

## 2. 设计

模板用 `embed.FS` 内嵌进框架库（`scaffold/templates/`），模板随框架版本演进；`axon new` 不带参数时列出可用模板。模板内置完整注释版 `config.toml`（覆盖全部常用配置段与默认值，云厂商子键见对应能力文档），生成时复制为项目 `config.toml`——它只做发现/起始模板，运行时合并靠「代码默认值 + 部分覆盖」。同时生成项目 `README.md`，包含 quickstart、命令表、make 表、注册约定与各能力最小示例。

**框架版本解析**：`FrameworkVersion` 为可构建期注入变量（`-ldflags -X github.com/yekern/axon/scaffold.FrameworkVersion=vX.Y.Z`）；发布构建从 build info 读取真实版本，不写 replace。本地源码/带 VCS 伪版本的开发构建自动在生成项目 `go.mod` 写入 `replace github.com/yekern/axon => <框架源码目录>` 与 `v0.0.0` 占位依赖，保证 `go mod tidy && go build ./...` 开箱可编译；本地多机迁移时需移除 replace 或使用发布版本。

**生成事务与升级元数据**：T112 将实现拆为 `scaffold/plan.go`（模板选择、`templatePlan`、框架版本解析、随机密钥/模板数据、目标目录校验）、`scaffold/render.go`（模板树遍历/输出重命名、内存渲染+gofmt、原子文件写入）、`scaffold/metadata.go`（`ProjectMetadata`/`ReadMetadata`/`.axon.json` 写入）与 `scaffold/scaffold.go`（`generateWithTemplate` 事务编排/临时目录/原子 commit/失败清理）。`Generate` 先校验目标目录不存在或为空（非空直接拒绝，保留用户文件），再解析框架版本与随机密钥；实际写入在目标父目录的 `.axon-scaffold-*` 临时目录中进行。全部模板渲染/gofmt、空目录创建和 `.axon.json` 写入成功后，若目标是已存在的空目录则先删除空目录，再用 `os.Rename` 原子落位到目标；任意模板 parse/render、gofmt、文件写入或元数据写入失败都会删除临时目录，目标保持不存在或原有空目录，且不留下临时残留。生成目录权限 `0755`，普通文件 `0644`，`.env` 保持 `0600`。项目根写入 `scaffold.MetadataFile`（`.axon.json`，`schema_version=1`、`framework_version`、`template`、`template_version`、`module`、`app_name`），可通过 `scaffold.ReadMetadata(dir)` 读取；该元数据仅作为未来 `axon upgrade` 的版本基础，本版本**不新增升级命令**，`TemplateName="default"`、`TemplateVersion="1"` 由 scaffold 常量维护。

生成的业务项目结构（约定，随模板版本演进）：

```
<project>/
├── go.mod              # module = 用户传入路径
├── .axon.json          # 框架/模板版本元数据(未来升级用;只读参考)
├── main.go             # bootstrap.Run(bootstrap.Options{...})
├── config.toml         # 完整注释配置（默认值可运行）
├── config/             # 业务类型化配置段（config.go 注册表 + payment.go 示例；新增 *.go 自动 init 注册）
├── .env.example / .env # 密钥（.env 已 gitignore）
├── .gitignore          # 默认忽略 dist/、bin/、/storage/、.env*（保留 .env.example）、二进制/测试覆盖率、vendor/go.work、IDE/OS
├── README.md           # 命令、make、能力用法速查
├── AGENTS.md           # AI 编码助手项目指南（`axon new` 默认生成，可用 `axon agent:init --force` 更新）
├── app/
│   ├── providers.go    # 根组装：ServiceProvider 接口 + providerList(...) + Commands
│   ├── providers/      # 业务 Provider 子包（package providers）
│   │   ├── app.go      # AppServiceProvider：显式 Bind factories/seeders/policies 到 Application-scoped 注册表
│   │   ├── routes.go   # RouteServiceProvider：接收 app.Middleware() + routes.Register
│   │   ├── events.go   # EventServiceProvider：事件构造器 + 监听器绑定
│   │   └── cron.go     # CronServiceProvider：cron 任务注册
│   ├── middleware.go   # 业务中间件列表组装（make middleware 生成 app/middleware/<name>.go）
│   ├── configure.go    # 代码级配置（动态 disks/connections 等）
│   ├── routes/         # 独立路由包（唯一注册入口 routes.Register）
│   │   ├── routes.go   # Register(r)：调用 web / api / ws / 后续自定义分组
│   │   ├── web.go      # Web 路由（/、/prefs；session/cookie/CSRF 示例）
│   │   ├── api.go      # /api 路由组（ping/echo/me；JSON API + JWT 保护示例）
│   │   └── ws.go       # 受 .Auth() 保护的 /ws WebSocket 路由
│   └── console/        # 业务 CLI 命令包（hello.go、token.go、worker.go）
├── internal/
│   ├── models/         # gorm 模型（starter post.go）
│   ├── repositories/   # 仓储（starter post.go，基于 database.Repository）
│   ├── services/       # 业务服务（starter Greeter 构造注入示例）
│   ├── handlers/       # 请求处理器（starter home/ping/auth 示例）
│   ├── requests/       # 请求 DTO（starter EchoRequest / PingQuery + make request）
│   ├── events/         # 事件结构 + 注册表（starter UserRegistered + make event）
│   ├── listeners/      # 事件监听器 + 注册表（starter UserRegistered 监听）
│   ├── jobs/           # 队列 job + 注册表（starter demo job + make job）
│   ├── notifications/  # 多通道通知（starter Welcome + make notification）
│   ├── policies/       # auth.Policy（包内收集 + make policy，由 AppServiceProvider 显式 Bind 到 scoped registry）
│   └── tasks/          # cron 任务注册表（make task 生成）
├── database/
│   ├── factories/      # 模型工厂定义（starter post + make factory，包内收集，由 AppServiceProvider 显式 Bind）
│   ├── seeders/        # 数据填充（starter post + make seeder，包内收集，由 AppServiceProvider 显式 Bind；注入 Application-scoped DB/factory）
│   └── migrations/     # 版本化迁移（starter 00001_create_posts.sql + make migration）
├── locales/            # zh.toml / en.toml
├── public/             # 静态资源 + 域名验证文件（提交进 git；serve 挂到 /）
├── views/              # html/template 模板（home.html / prefs.html）
└── examples/           # 能力示例包（auth/cache/crypto/notification/queue_event/cron/storage_http/captcha_ws/validation/database/mail_sms/i18n/utils；随 go build 编译）
```

> `public/` 提交进 git（静态资源、验证文件），`storage/` 是运行时数据（git 忽略）——两者生命周期不同，故不合并。

**路由与 starter 示例**：

- **独立路由包**：`app/routes`（`package routes`）只负责路由注册；`RouteServiceProvider.Register` 负责业务中间件 + `approutes.Register(r)`。web / api / 后续自定义路由按领域拆文件；项目规模再大时可拆 `routes/web`、`routes/api` 子包，默认模板不预拆。
- **web 示例**：`GET /`（`web.home`）渲染 `views/home.html`（i18n）；`GET /prefs` + `POST /prefs` 演示 session + 业务 cookie + CSRF 表单（`views/prefs.html` 含 `_csrf` 隐藏字段与 `{{csrf}}`），保存后 303 重定向。
- **api 示例**：`/api` 组注册 `GET /api/ping`（`api.ping`，service 构造注入）、`POST /api/echo`（`api.echo`，使用 `requests.EchoRequest` + `Bind` -> `c.BindAndValidate`，失败 422 本地化字段错误；公开演示端点显式 `.NoCSRF()`，Bearer API 默认自动豁免 CSRF）与受保护子组 `api.Group("").Auth()` 下的 `GET /api/me`（`api.me`，组级 `.Auth()` JWT 保护，返回 `c.Identity()`）。
- **auth 与 WebSocket 示例**：`app/console/token.go` 提供 `token:issue <user-id> [--tenant] [--roles]` 为 default guard 签发演示 token（production 需 `--force`）；`app/routes/ws.go` 注册 `.Auth()` 保护的 `GET /ws`（`ws.connect`），浏览器用 `["Bearer", token]` 子协议握手，连接后收到 welcome JSON。
- **数据库链路示例**：`internal/models/post.go` + `internal/repositories/post.go` + `database/migrations/00001_create_posts.sql` + `database/factories/post.go` + `database/seeders/post.go`；`AppServiceProvider.Register` 显式调用 `factories.Bind(app)`/`seeders.Bind(app)`，由 `NewPostSeeder(app)` 注入 Application-scoped DB 与 factory registry（无包级 `DB` 变量）；`go run . migrate && go run . seed` 可写入 starter 数据（GORM 单数表名 `post`）。`examples/database.go` 演示通过 Repository 写入。
- **starter handler/service/request**：`internal/handlers/{home,ping,auth}.go`、`internal/services/greeter.go`、`internal/requests/echo.go` 与 `make handler`/`make service`/`make request` 风格一致。
- **console 业务命令**：`app/console/{hello,token,worker}.go` 演示 `CommandProvider` 惰性 `boot()`;业务命令由 `bootstrap.NewRootCommand` 在注册后自动包装 `defer shutdownBooted()`(含已有父命令下的新子命令),返回或报错都会执行 close hooks + `logger.Sync()`。
- **事件**：`internal/events` 注册事件构造器（供队列桥反序列化），`internal/listeners` 注册监听器；`EventServiceProvider.Register` 调用 `events.Bind` + `listeners.Bind`。starter 的 `UserRegistered` 事件与监听器自动接线；`make event`/`make listener` 生成的同包文件通过 `init` 自动注册。
- **Policy / Factory / Seeder 显式装配(T136)**：`app/providers.go` 不再 blank import `internal/policies`、`database/factories`；这些包也不再调用框架全局默认注册表（`auth.RegisterPolicy`/`factory.Define`/`seed.Register`）。生成文件通过包内收集器登记条目，`AppServiceProvider.Register` 显式调用 `policies.Bind(app)`/`factories.Bind(app)`/`seeders.Bind(app)`，分别写入 `app.RegisterPolicy`、`app.Factories()`、`app.Seeders()` 的 Application-scoped 注册表；`seeders.Bind` 在构造 seeder 时注入 app-scoped DB/factory。`make policy/factory/seeder` 生成的文件沿用包内收集，重新启动后自动由同一 Provider 装配；无 `init()` 全局注册副作用。
- **定时任务**：`internal/tasks` 注册表由 `CronServiceProvider.Register` 在 bootstrap 时 `Apply(app.Cron())`；`serve` 启动调度器，`make task` 生成文件通过 `init` 自动注册。
- **业务配置段**：`config/config.go` 提供 `Register`/`Sections()`，`config/payment.go` 示例声明 `Payment` 结构体 + `NewSection("payment", Payment{...}, WithValidator(...))` 并在 `init` 注册；`main.go` 传 `ConfigSections: config.Sections()`。同一段的默认值、`config.toml [payment]`、同目录 `payment.toml`(或 `config/payment.toml`)、`AXON_PAYMENT_*` 环境变量在启动时合并，运行时可通过 `PaymentSection.Set/SetTemp/Reset/Watch` 覆盖与监听；新增 `config/xxx.go` 仿照该模式即可。
- **能力示例包**：`examples/*.go` 按能力提供可编译的函数级示例(auth JWT/Policy、cache+lock、crypt+GORM Encrypted、notification、queue/event、cron、storage/httpclient、captcha/websocket、validation、database、mail_sms、i18n、utils)；不注册路由、不影响启动,随 `go build ./...` 编译校验,并与 `internal/notifications/welcome.go` starter 配套；完整配置/用法见仓库 `docs/manual/README.md`(按能力拆分多篇文档;生成项目 README 列出对应文件)。

**异步 worker（queue / event bridge / notification）**：

- `app/console/worker.go` 注册 `worker` 命令：boot 后启动三类消费者（按 `[queue] concurrency` 并发）：
  1. `EventDispatcher.Consume(app.Name()+"-events")` —— 消费 `EmitQueue` 事件桥；
  2. `Notifier.Consume(...)` —— 消费 `SendAsync` 通知；
  3. 遍历 `internal/jobs.Snapshot()`，每个注册 topic 一个 `Queue.Consume(topic, app.Name()+"-jobs", handler)`。
- 收到 SIGINT/SIGTERM 时取消 context，等待消费者退出，正常返回 nil；任一消费者返回非取消错误会取消其余消费者并返回该错误；业务命令 wrapper 随后执行 teardown。
- `internal/jobs/registry.go` 提供 `Register/Snapshot/Topics`；starter 注册 `demo` job，`make job` 生成文件 `init` 自动注册，启动 `worker` 即消费。

### make 命令（文件生成）

> 本文中的 `make <kind>` 均指在生成项目根目录执行 `axon make <kind>`；`axon` CLI 需已安装或构建并在 PATH 中（`go install github.com/yekern/axon/cmd/axon@latest` 或本地 `go build -o axon ./cmd`）。

在生成的项目目录内运行（`axon new` 之后），按约定生成单个文件，复用 `new` 的模板引擎与命名转换（`util.ToSnakeCase`/`util.ToPascalCase`）：

| 命令 | 生成文件 | 说明 |
|---|---|---|
| `axon make model <Name> --fields "name:string age:int"` | `internal/models/<name>.go` | gorm 结构体 + `gorm`/`json` tag |
| `axon make repository <Name>` | `internal/repositories/<name>.go` | 基于 `database.Repository[models.<Name>]` 的仓储骨架（先生成 model） |
| `axon make handler <Name>` | `internal/handlers/<name>.go` | 处理器骨架（构造函数 + `Index`；request 绑定示例见 `ping.go`） |
| `axon make test <Name>` | `internal/handlers/<name>_test.go` | `testutil.NewApp` 的 handler `Index` 测试骨架（先生成 handler） |
| `axon make service <Name>` | `internal/services/<name>.go` | 服务骨架（构造函数注入） |
| `axon make request <Name> --fields "name:string"` | `internal/requests/<name>.go` | 请求 DTO（`json/form/validate:"required"` tag）+ `Bind(c *router.Context) bool` |
| `axon make provider <Name>` | `app/providers/<name>.go`（`package providers`） | `ServiceProvider` 骨架（`Register`），在 `app/providers.go` import 生成包并加入 `providerList(...)` |
| `axon make command <Name>` | `app/console/<name>.go`（`package console`） | 业务命令骨架（`CommandProvider.Register(root, boot)`，追加到 `Commands` 切片） |
| `axon make middleware <Name>` | `app/middleware/<name>.go`（`package middleware`） | 中间件骨架（`func <Name>Middleware() router.MiddlewareFunc`，在根 `app/middleware.go` import 生成包并追加到 `Middleware()` 切片；由 `app/providers.go` 注入 `RouteServiceProvider`） |
| `axon make event <Name> --fields "user_id:string"` | `internal/events/<name>.go` | 事件结构 + `Name()` + `init` 注册构造器 |
| `axon make listener <Name>` | `internal/listeners/<name>.go` | `event.Handler` 骨架 + `init` 按事件名注册（`Handle`） |
| `axon make job <Name>` | `internal/jobs/<name>.go` | `queue.Handler` job 骨架 + `init` 注册 topic（`worker` 消费） |
| `axon make notification <Name>` | `internal/notifications/<name>.go` | `notification.Notification` 骨架（Channels/Mail/Sms/Ws） |
| `axon make policy <Name>` | `internal/policies/<name>.go` | `auth.Policy` 骨架 + 包内收集，`policies.Bind(app)` 显式装配 |
| `axon make task <Name>` | `internal/tasks/<name>.go` | cron 任务骨架 + `init` 注册（`s.Add("@every 1h", ...)`） |
| `axon make migration <Name>` | `database/migrations/<ts>_<name>.sql` | goose Up/Down 迁移（含示例 SQL 注释） |
| `axon make factory <Name>` | `database/factories/<name>.go` | 模型工厂（`DefineIn` 骨架 + gofakeit 填充，包内收集，`factories.Bind(app)` 显式装配） |
| `axon make seeder <Name>` | `database/seeders/<name>.go` | Seeder 骨架（包内收集，`seeders.Bind(app)` 显式装配） |

- **命名转换与命名保护**：`user_order` → 文件 `user_order.go`、类型 `UserOrder`；名称必须以字母开头且只含字母/数字/下划线（下划线开头的文件会被 Go 忽略）。
- **子目录**：除 `migration` 外的 17 类 Go 生成器都支持把 `<Name>` 写成 `<dir>/<Name>`（支持多级，如 `api/v1/User`），输出到各自目标目录下的 `<dir>/<name>.go`（`provider` 在 `app/providers/<dir>/<name>.go`、`middleware` 在 `app/middleware/<dir>/<name>.go`；`command` 在 `app/console/<dir>/`）；生成文件 `package` 取最后一级目录名，`repository` 自动导入同 `<dir>` 的 `internal/models/<dir>` 包（如 `axon make model billing/Invoice` + `axon make repository billing/Invoice` → `models "…/internal/models/billing"`）。目录段必须是小写 Go 标识符（字母开头，仅小写字母/数字/下划线，且非 Go 关键字）。子目录文件是独立 Go 包：`event`/`listener`/`job`/`policy`/`task`/`factory`/`seeder` 向对应根注册包登记（`events.Register`/`listeners.Handle`/`jobs.Register`/`policies.Register`/`tasks.Register`/`factories.Register`/`seeders.Register`），需在模块 Provider/装配处 import 该子包（可空白导入）以触发 `init`/包初始化；`migration` 保持 `database/migrations/*.sql` 扁平输出（goose 只扫描迁移目录根；旧项目仅有顶层 `migrations/` 时沿用旧目录）。
- **覆盖保护**：`axon make` 对已存在目标文件报错拒绝覆盖（`migration` 按新版本号生成新文件）；`axon new` 拒绝非空目标目录，避免覆盖用户修改与轮换 `.env` 密钥。
- **字段解析**：`model`/`event`/`request` 支持 `--fields "name:type ..."`；支持内置类型与 `time.Time`（自动补 `time` import），其它包限定类型在写文件前报错；外键/关联等复杂字段不自动生成，骨架留 TODO。
- **注册约定**：`internal/events`/`internal/listeners`/`internal/jobs`/`internal/tasks` 使用包内注册表并由对应 Provider/Cron/worker 绑定；`internal/policies` 与 `database/{factories,seeders}` 由包内收集器登记条目，再由 `app/providers` 的 `AppServiceProvider.Register` 显式 `Bind(app)` 写入 Application-scoped 注册表，不依赖 blank import 或框架全局 registry。业务装配按领域拆为 `app/providers` 子包中的 `AppServiceProvider`/`RouteServiceProvider`/`EventServiceProvider`/`CronServiceProvider`，在根 `app/providers.go` 的 `providerList(...)` 显式有序注册；`RouteServiceProvider` 的 middleware 由根 `app/middleware.go` 注入，避免子包反向依赖根包。自定义 provider 实现 `ServiceProvider.Register(*axon.Application) error` 后 import 并加入该列表即可。`Commands`/`Middleware` 是显式切片。`request`/`notification` 为直接构造使用，无需注册。
- **starter 视图**：模板自带 `views/home.html` 与 `views/prefs.html`；`make migration` 为版本号创建独占锁文件，避免并发调用产生重复 goose 版本。
- **可选后续**：`make route`（路由片段，需要约定如何更新 `routes.Register`）。
- **约束**：`make` 是**一次性文件生成**，不是编译期代码生成（不违背「不用 wire/go:generate」的非目标）；只在已生成的项目目录内运行（检测 `app/`/`internal/` 布局，否则报错）。

## 3. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-1 | 模块定位 | 脚手架生成器（框架库 + `axon new` 模板生成） |
| Q-21 | make 命令 | 文件生成 18 类：model/repository/handler/test/service/request/provider/command/middleware/event/listener/job/notification/policy/task/migration/factory/seeder，复用 `new` 模板引擎 + `util` 命名转换 |
| Q-22 | 路由组织 | 生成项目使用独立 `app/routes` 包（`routes.go` + `web.go` + `api.go`），`app/providers.go` 只做装配；starter 带 web/api handler 与 service 示例 |
| Q-23 | provider 组织 | 模板把领域 Provider 放进 `app/providers/*.go`（`package providers`：App/Route/Event/Cron），根 `providers.go` 只负责用 `providerList(...)` 显式聚合；核心装配仍在框架 `bootstrap`（kernel），不新增容器/两阶段。`make provider <Name>` 生成 `app/providers/<name>.go` 的 `ServiceProvider` 骨架，import 生成包后加入 `providerList(...)` 即生效 |
| Q-36 | 业务命令 | 模板带 `app/console/hello.go` starter，`make command` 生成 `app/console/<name>.go`；业务命令注册后自动 `defer shutdownBooted()`，返回与报错路径都清理单例资源 |
| Q-37 | 模板可用性 | 生成完整注释 `config.toml` + 项目 `README.md` 能力速查；starter 增加 web session/cookie/CSRF 表单、request DTO；`make middleware` 生成 `app/middleware/<name>.go`，import 该包后加入 `Middleware()` |
| Q-38 | 业务构件 make | 新增 event/listener/job/notification/request/policy/task 生成器；事件的构造器/监听器、job、policy、task 通过预置注册表 + `init` 自动接线，Factory/Seeder 保持同模式 |
| Q-39 | 异步 worker | 生成 `worker` 命令消费 event bridge / notifications / 注册 job topics；支持 SIGINT/SIGTERM 优雅退出，starter 带 demo job 与 event/listener 示例 |
| Q-40 | 能力文档与模板示例 | 新增按能力拆分的 `docs/manual/*.md`(配置/用法/示例代码);生成项目新增可编译的 `examples/` 示例包与 `internal/notifications/welcome.go` starter |
| Q-41 | 模板缺口补齐 | 生成项目增加 auth(`/api/me` + `token:issue`)、数据库(starter Post/仓储/迁移/工厂/填充/DB provider)、受保护 `/ws` 路由与 database/mail_sms/i18n 示例;`make` 扩充 repository/test 至 18 类 |
 | Q-42 | 生成事务与升级元数据 | 生成过程写 `.axon-scaffold-*` 临时目录并原子 rename,失败清理不留半成品;写 `.axon.json` 保存框架/模板版本,不新增 upgrade 命令(留未来版本) |
| Q-43 | 构建命令 | 新增 `axon build`：在项目根目录构建 `dist/<app>[.exe]`，支持 `--os`/`--arch`、`--targets`、`--output`、`--tags`、`--ldflags`、`--version`（注入 `main.version`）、`--cgo`；默认 `CGO_ENABLED=0`，显式 `--cgo` 或环境 `CGO_ENABLED` 可覆盖 |
| Q-44 | SQLite 可选 | SQLite 驱动仅在 `cgo` 构建标签启用时编译；默认 `CGO_ENABLED=0` 构建不含 SQLite 也不含 CGO，用户需要 SQLite 时自行开启 CGO；`axon build` 默认纯 Go 交叉编译，模板 `main.go` 提供 `var version` 供 `-X main.version` 注入 |

## 4. 任务

- T9 脚手架生成器：内嵌模板 + `axon new` 命令，冒烟「生成 → 编译 → 启动」；生成 `app/routes` 包、`app/console/{hello,token,worker}.go`、starter web/api/auth/ws handler、request、event/listener、job、service、view、完整配置与 README
- T9b make 命令：model/repository/handler/test/service/request/provider/command/middleware/event/listener/job/notification/policy/task/migration/factory/seeder 十八类生成，验收各生成物可编译、自动注册约定一致
- T41 异步 worker starter：`worker` 命令并发消费 event bridge / notifications / job topics，信号优雅退出；`make job` 与 starter demo job 可被消费
- T42 能力使用手册与模板示例：新增按能力拆分的 `docs/manual/*.md` 与索引;生成项目增加 `examples/` 能力示例包与 `internal/notifications/welcome.go`,README 增加示例文件对照表
- T43 模板缺口补齐：auth(`/api/me` + `token:issue`)、数据库 starter 链路(Post/仓储/迁移/工厂/填充/provider)、受保护 `/ws`、database/mail_sms/i18n 示例;`make repository`/`make test`
- T67 生成事务与升级元数据：临时目录渲染 + 原子落位 + 失败清理;`.axon.json` 记录框架/模板版本与 `ReadMetadata`
- T112 生成流程阶段化：`plan.go`（模板计划/框架版本/密钥数据）、`render.go`（模板树渲染/重命名/gofmt/atomicWrite）、`metadata.go`（升级元数据）、`scaffold.go`（事务编排/commit/回滚）；`Generate`/`GenerateMinimal` 与生成物/metadata 语义保持不变。

## 5. 验收（路由包 + starter 示例 + make + worker）

| 验收项 | 命令 / 场景 | 预期 |
|---|---|---|
| 模板单测 | `go test ./scaffold` | 通过；生成文件含 `README.md`、`app/console/{hello,token,worker}.go`、`app/routes/{routes,web,api,ws}.go`、`internal/{models,repositories,handlers/auth,events,listeners,jobs,requests,policies,tasks}`、`database/{factories,seeders}/post.go`、`database/migrations/00001_create_posts.sql`、`views/{home,prefs}.html`；旧 `app/routes.go` 不再生成 |
| 生成项目编译 | `axon new example.com/demo` → `go mod tidy` → `go build ./...` | 通过；本地源码构建自动写入 `replace github.com/yekern/axon => <框架目录>`，发布构建写入真实框架版本；`scaffold` 集成测试通过真实 Go 工具链验证 |
| 路由清单 | `go run . routes:list` | 输出 `GET /`、`GET /prefs`、`POST /prefs`、`GET /api/ping`、`GET /api/me`、`POST /api/echo`、`GET /ws` 及 `/healthz` `/readyz` |
| Auth starter | `go run . token:issue u1 --roles admin`;`/api/me` 无 token / 带 Bearer | 签发 access/refresh token（production 无 `--force` 拒绝）；无 token 401，带 token 200 返回 Identity |
| Database starter | `go run . migrate && go run . seed`;`CreatePostDemo` | 建 `post` 表；seed 写入 2 条；Repository 写入成功 |
| Web 渲染与表单 | `go run . serve` 后访问 `/`；`/prefs` GET 带 cookie + CSRF token，POST `theme=dark` | `/` 返回 HTML（中文 `欢迎` / 英文 `Welcome`）；`/prefs` GET 200 含 `_csrf` 隐藏字段；POST 303 → GET 显示 `dark` 并写入 cookie |
| API 示例 | `GET /api/ping?name=axon`；`POST /api/echo` 合法/缺字段 | ping 200 `hello, axon`；echo 200 回显；缺字段 422 `code=10001` 且 `data.message` 本地化 |
| Console starter | `go run . hello World` | 输出 `hello, World (app=demo env=local)`；命令结束执行 close hooks |
| Worker starter | `go run . worker` 启动后 SIGTERM | 日志 `worker started: jobs=[...]`；退出码 0；无 panic |
| make 全量 | 生成 `model/repository/handler/test/service/request/event/listener/job/notification/policy/task/provider/command/middleware/migration/factory/seeder` 后 `go mod tidy && go build ./... && go test ./...` | 全部生成物编译/测试通过；`repository` 引用 `models.<Name>`；`test` 基于 `testutil` 断言 200/0 |
| 配置与 README | 检查生成 `config.toml` / `config/config.go` / `config/payment.go` / `README.md` | 配置含 `[queue]/[cron]/[storage]/[mail]/[sms]/[session]/[csrf]/[cors]/[ratelimit]/[tracing]/[cookie]/[api_docs]` 等段；`main.go` 传 `ConfigSections: appconfig.Sections()`；README 含 quickstart、make 表、业务配置段与能力示例 |
| 默认 `.gitignore` | 生成项目执行 `git init` 后检查 `.env`、`/storage/`、`dist/` 等；`.env.example` 仍可跟踪 | 默认模板与 minimal 模板均生成完整忽略规则：`dist/`、`bin/`、二进制/测试覆盖率、`/storage/`、`*.log`、`.env`/`.env.*`（`!.env.example`）、`/vendor/`、`go.work*`、IDE/OS 文件 |
| 配置段合并 | 在生成项目添加 `payment.toml` 或 `[payment]` 并 `PaymentSection.Get(app.Config())` | 默认 < `config.toml [payment]` < `payment.toml` < `AXON_PAYMENT_*` 合并生效;`Set/SetTemp/Watch` 运行时覆盖/回退正确;未知 key/段启动报错 |
| 能力示例包 | 生成项目 `examples/*.go` + `internal/notifications/welcome.go` 后 `go build ./...` | 示例全部编译通过;README 示例对照表列出 auth/cache/crypto/notification/queue_event/cron/storage_http/captcha_ws/validation/database/mail_sms/i18n/utils;字段与 APP 名正确渲染 |
| 使用手册 | 检查 `docs/manual/README.md` 与各能力子文档 | 全局入门 3 篇 + 能力文档 29 篇(共 33 篇);每项含配置/用法/示例/相关文档,并从 `docs/README.md` 可达 |
