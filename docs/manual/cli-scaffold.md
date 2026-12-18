# CLI、Console、make 与项目模板

> 状态:已确认|日期:2026-12-17
> 关联代码:`command.go`、`bootstrap/run.go`、`bootstrap/{serve,migrate,routes,seed,keygen}.go`、`cmd/`、`scaffold/`
> 契约:[core-architecture.md](../architecture/core-architecture.md) §6、[scaffold.md](../architecture/scaffold.md)
> 取代:无|被取代:无

## 1. 框架 CLI(axon)与项目命令的归属

安装框架命令:`go install github.com/yekern/axon/cmd/axon@latest`;本地源码开发可用 `go build -o axon ./cmd`。`axon` 二进制提供脚手架命令(`new`/`make`/`build`),并复用 `bootstrap.NewRootCommand` 的内置命令签名；**应用内命令(`serve`/`migrate`/`seed`/`routes:list`/`token:issue`/`worker` 等)必须在生成项目目录用项目入口 `go run . <command>` 执行**，因为只有生成项目的 `main.go` 会传入 `Providers`/`Commands`/`Configure`。直接在框架仓库跑 `axon serve` 不会加载业务路由/Provider/Seeder。

| 框架 CLI 命令 | 说明 |
|---|---|
 | `axon new <module> [--minimal]` | 生成业务项目骨架(同时生成 `AGENTS.md`);无参列出模板(`default`/`minimal`);`--minimal` 生成无 Redis/JWT/i18n/云 SDK 的最小 API 项目;拒绝覆盖非空目录 |
 | `axon make <kind> <Name> [--fields ...]` | 在生成项目目录内生成单文件 |
 | `axon build [--os os] [--arch arch] [--targets os/arch,...] [--output dir] [--tags tags] [--ldflags flags] [--version version] [--cgo]` | 在生成项目根目录构建可执行文件（默认当前平台，输出 `dist/<app>[.exe]`；交叉目标自动附加 `-<os>-<arch>`）；默认 `CGO_ENABLED=0`，`--cgo` 或环境 `CGO_ENABLED=1` 开启 CGO（SQLite 必需）；`--version` 注入 `main.version` |
| `axon agent:init [--skill] [--force] [--skill-dir dir]` | 在当前 Axon 项目根目录生成/更新 `AGENTS.md`;`--skill` 额外生成 `SKILL.md`(默认 `.claude/skills/axon/SKILL.md`);目标已存在默认拒绝,`--force` 覆盖 |
| `axon key:generate` | 读取 `--config` 路径（默认 `./config.toml`）中 `app.key` / 默认 JWT secret 的活跃 `${VAR}` 占位符，输出同名 `.env` 变量（新模板 `APP_KEY=base64:...` / `JWT_SECRET=...`，支持自定义占位符；注释忽略、混合同时输出；旧模板/无法解析配置回退 `AXON_*`）。独立命令，不 boot 配置/DB；也可在项目内 `go run . key:generate` |
| `axon crypt:reencrypt`（别名 `reencrypt`） | 批量重加密 `crypt.Encrypted` 列；支持 `--dry-run`、`--force`、`--backup-file`、`--rollback-file`、`--error-file`（见 [crypt.md](crypt.md)） |
| `axon --version` / `axon -v` / `axon version` | 输出版本号；`go install ...@latest` 安装的二进制从 build info 读取对应 tag，本地源码构建读取本地 VCS 版本，缺少版本信息时输出 `dev` |

- `--config <path>` 全局 flag 指定配置文件(默认 `./config.toml`);命令惰性 boot,`key:generate`/`help` 不需要加载配置/DB。

### 1.1 `axon build`

在生成项目根目录（存在 `go.mod` 与 `main.go`）执行：

```bash
axon build                              # 当前平台 -> dist/<app>（Windows 加 .exe）
axon build --os linux --arch amd64      # 生成 dist/<app>-linux-amd64
axon build --targets linux/amd64,darwin/arm64,windows/amd64 --output build
axon build --tags axon_core --version 1.2.3
axon build --cgo                        # 需要 SQLite 时开启 CGO（CGO_ENABLED=1）
```

- 默认设置 `CGO_ENABLED=0`，不编译 SQLite，适合 macOS/Windows 交叉编译到 Linux 部署；若环境变量已显式设置 `CGO_ENABLED` 会保留该值（也可用 `--cgo` 强制 `1`）。
- SQLite 驱动由 `cgo` 构建标签控制：只有开启 CGO 才编译 `mattn/go-sqlite3`。未开启 CGO 时仍可用 MySQL/PostgreSQL；运行 sqlite 配置会报 `sqlite driver requires cgo`。
- 输出目录默认 `dist/`；单目标且为当前平台输出 `<app>[.exe]`，其余情况自动附加 `-<os>-<arch>`，多目标统一带后缀避免覆盖。
- `--version` 通过 `-ldflags -X main.version=<version>` 注入生成项目 `main.go` 的 `var version`。构建前会检查包 main 是否声明了 string 变量 `version` 且实际使用：缺失、类型非 string、非字符串字面量初始化或未被使用时会直接报错，不再静默忽略。v0.2.9 之前生成的项目 `main.go` 仍是字面量版本号，需改为 `var version = "0.1.0"` 并在 `bootstrap.Options`/`minimal.Options` 传 `Version: version`（当前默认/minimal 模板均已内置）。

## 2. 生成项目命令

生成项目的 `main.go` 调用 `bootstrap.Run(bootstrap.Options{Providers: app.Providers, Commands: app.Commands, Configure: app.Configure, ConfigSections: appconfig.Sections()})`(业务段定义在 `config/*.go`,TOML 可写 `config.toml [section]` 或同目录 `<section>.toml`):

- 框架内置命令(在项目根目录用 `go run . <cmd>`):`serve`、`migrate` / `migrate:rollback` / `migrate:status` / `migrate:fresh`、`routes:list`、`docs:generate [--out file] [--format json]`、`key:generate`、`seed [--only a,b] [--force]`;
- **最小 boot profile**:`migrate` 系列、`seed`、`routes:list` 只加载配置/日志/数据库/router 与轻量内存 provider 脚手架(事件/cron 不启动、不连接 Redis/WebSocket/notification/queue);Redis 不可达时这些维护命令仍可工作。提供 `app.key`(含 previous keys)或 `Options.Cipher` 时最小 profile 同时装配 cipher,`crypt.Encrypted` 模型可在 `seed` 中正常读写;两者都缺失时维护命令仍可运行,但 `app.Cipher()` 为 nil,加密字段不可用。`serve`、`docs:generate`、`token:issue`、`worker`、业务命令仍使用完整 `Bootstrap`,要求 Redis 等完整依赖可用。最小 profile 下自定义 Provider 只能依赖 DB/Config/Logger/Router/内存 Cache/事件注册/Cron 注册,不应访问 Queue/Notifier/WebSocket 等完整运行时能力。
- 业务 starter 命令:`hello`(演示惰性 boot)、`token:issue`(演示 JWT 签发,production 需 `--force`)、`worker`(异步消费者,见 [worker.md](worker.md))。

自定义业务命令实现 `axon.CommandProvider`:

```go
type CommandProvider interface {
    Register(root *cobra.Command, boot func() (*axon.Application, error)) error
}

type ReportCommand struct{}
func NewReport() *ReportCommand { return &ReportCommand{} }
func (c *ReportCommand) Register(root *cobra.Command, boot func() (*axon.Application, error)) error {
    cmd := &cobra.Command{
        Use: "report:daily",
        Short: "生成日报",
        RunE: func(cmd *cobra.Command, args []string) error {
            app, err := boot() // 惰性启动完整 Application
            if err != nil { return err }
            _ = app // 可访问 DB/Cache/Logger 等
            return nil
        },
    }
    root.AddCommand(cmd)
    return nil
}
```

- 把 `NewReport()` 加入 `app.Commands` 切片即可注册。
- `bootstrap.NewRootCommand` 会在业务命令注册后自动包装新命令树(包含挂在已有父命令下的新子命令):`RunE`/`Run` 结束时执行 `shutdownBooted()`(close hooks + `logger.Sync()`),无论成功还是返回错误,资源不泄漏。
- 生成:`axon make command Report` -> `app/console/report.go`(`package console`)。

## 2.1 最小 API 运行时与按需能力(T83)

不需要 Redis/JWT/i18n/云 SDK 的纯 JSON API 可直接使用 `github.com/yekern/axon/minimal`：

```go
package main

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/yekern/axon/minimal"
)

func main() {
	_ = minimal.Run(minimal.Options{
		Name: "minimal-api",
		Register: func(e *gin.Engine) error {
			e.GET("/api/ping", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"pong": true}) })
			return nil
		},
	})
}
```

- `minimal.New(minimal.Options{ConfigPath, ConfigSections, Configure, Register, Middlewares})` 用于测试/嵌入；`App.Handler()`、`App.Run(ctx)` 提供 HTTP 与优雅关闭；内置 `/healthz`、`/readyz`。
- 该包依赖图不含 Redis/JWT/i18n/数据库驱动/Storage/Queue/云 SDK；`scripts/measure-minimal.sh` 可复现度量（当前环境：minimal 382 个依赖包、完整 CLI 993 个；二进制约 22 MiB vs 104 MiB；T99 细粒度驱动标签度量见下）。
- 完整 `bootstrap` 运行时支持按配置关闭未用能力：`[redis] enabled=false`、`[jwt] enabled=false`、`[i18n] enabled=false`、`[ws] enabled=false`、`[queue] enabled=false`（默认均 true，`*bool` nil 视为 true；关闭后对应组件/探针不创建）。例如关闭 Redis+queue+ws 后完整服务不再需要 Redis 运行；但依赖 JWT/I18n/WS/Queue 的路由应同时移除或保持开启。
- **SQLite 与 CGO**：SQLite 驱动按 Go `cgo` 构建标签可选编译（`database/sqlite_cgo.go` / `database/sqlite_nocgo.go`）；默认 `CGO_ENABLED=0` 构建不包含 SQLite，框架与生成项目可纯 Go 交叉编译。需要 SQLite 时自行设置 `CGO_ENABLED=1`（本机需 C 编译器）或使用 `axon build --cgo`；生成项目默认 `config.toml` 仍以 SQLite 作为本机零配置示例（`go run .` 默认开启 CGO），部署 MySQL/PostgreSQL 时无需 CGO。
- **核心-only 与细粒度驱动构建标签(T99)**：`go build -tags axon_core ./...` / 生成项目 `go mod tidy -tags axon_core && go build -tags axon_core ./...` 排除全部可选云存储/云短信/云邮件与 RocketMQ/RabbitMQ/NSQ SDK（保留 local storage、log/smtp mail、log sms、redis/database/sync queue）。细粒度可选标签：
  - filesystem：`axon_s3`、`axon_oss`、`axon_cos`、`axon_obs`、`axon_kodo`
  - sms：`axon_sms_aliyun`、`axon_sms_tencent`、`axon_sms_huawei`
  - mail：`axon_mail_aliyun`、`axon_mail_tencent`、`axon_mail_sendcloud`
  - queue：`axon_rocketmq`、`axon_rabbitmq`、`axon_nsq`
  默认完整构建包含全部内置驱动；`-tags 'axon_core,axon_s3'` 只启用核心+S3；默认构建也可用 `axon_no_<driver>` 显式剔除指定驱动。显式注册入口：`filesystem.S3Driver()`/`S3Driver` 等构造器配合 `bootstrap.Options.FilesystemDrivers/SmsDrivers/MailDrivers/QueueDrivers`；自定义驱动同名覆盖内置。生成项目 `app/drivers.go` 与 README 给出示例；`scripts/verify-driver-tags.sh` 验证标签组合矩阵。
- 生成项目默认仍是完整能力模板；也可用 `axon new --minimal example.com/demo` 生成最小 API 项目（基于 `minimal` 包，独立 `go.mod`/`config.toml`/`README.md`，无 Redis/JWT/i18n/云 SDK 依赖）。完整项目可用 `-tags axon_core` 精简可选驱动；T94 起 core tag 保留真实核心驱动测试（local storage / log sms / log mail / sync queue）。

## 3. 生成项目模板与注册约定

以下命令假设 `axon` CLI 已安装或构建并在 `PATH` 中（见上文安装方式）。生成项目内 `routes:list`/`migrate`/`seed` 走最小 boot profile，不要求 Redis 可达；`serve`/`worker`/`token:issue`/`hello` 等完整启动命令仍会校验 `[redis]` 连通性。

```bash
axon new example.com/demo
cd demo
go mod tidy
go build ./...

# 或生成最小 API 骨架
axon new --minimal example.com/mini-api
cd mini-api
go mod tidy
go test ./...
go run .
```
本地源码构建的 `axon` 执行 `axon new` 时，生成 `go.mod` 会自动写入 `replace github.com/yekern/axon => <当前框架源码目录>` 与 `v0.0.0` 占位依赖；发布版本构建（`go install github.com/yekern/axon/cmd/axon@latest`（或指定版本 tag）或通过 `-ldflags -X github.com/yekern/axon/scaffold.FrameworkVersion=vX.Y.Z` 注入）则写入真实框架版本且不加 replace。

目录:`app/`(根包仅组装: `providers.go`/`middleware.go`/`configure.go`/`routes/`/`console/`；`providers/` 子包放 starter App/Route/Event/Cron Provider 与 `make provider` 产物；`make middleware` 生成到 `app/middleware/`)、`internal/`(models/services/handlers/repositories/requests/events/listeners/jobs/notifications/policies/tasks)、`database/{factories,seeders,migrations}`、`views/`、`locales/`、`public/`、`examples/`、`config.toml`、`README.md`、`AGENTS.md`(AI Agent 项目指南)、`.axon.json`(框架/模板版本元数据,供未来升级使用)。starter 已含 `Post` 模型/迁移/仓储/工厂/填充、`/api/me` + `token:issue` 鉴权示例、`/ws` 保护路由与 `database/mail_sms/i18n` 示例文件。生成过程先写入临时目录，全部模板与 `.axon.json` 成功后再原子落位;失败不会留下半成品或临时目录。

下表命令均在生成项目根目录通过 `axon` CLI 执行(`make ...` 即 `axon make ...`;`<Name>` 为占位符):

| 生成器 | 输出 | 接线方式 |
|---|---|---|
| `axon make model <Name> --fields "name:string"` | `internal/models/<name>.go` | gorm 模型(支持 `time.Time`) |
| `axon make repository <Name>` | `internal/repositories/<name>.go` | `database.Repository[models.<Name>]` 仓储骨架(先生成 model) |
| `axon make handler <Name>` | `internal/handlers/<name>.go` | 构造 + Index;路由注册后使用 |
| `axon make test <Name>` | `internal/handlers/<name>_test.go` | `testutil.NewApp` handler 测试骨架(先生成 handler) |
| `axon make service <Name>` | `internal/services/<name>.go` | 构造注入;handler/路由引用 |
| `axon make request <Name> --fields ...` | `internal/requests/<name>.go` | `Bind(c)` 包装 `c.BindAndValidate` |
| `axon make provider <Name>` | `app/providers/<name>.go` | `package providers`,`ServiceProvider` 骨架(实现 `Register`),在 `app/providers.go` import 生成包并加入 `providerList(...)` |
| `axon make command <Name>` | `app/console/<name>.go` | append 到 `Commands` |
| `axon make middleware <Name>` | `app/middleware/<name>.go` | `package middleware`,在 `app/middleware.go` import 生成包并 append `<Name>Middleware()` 到 `Middleware()` |
| `axon make event <Name> --fields ...` | `internal/events/<name>.go` | `init` 注册事件构造器 + `Name()` |
| `axon make listener <Name>` | `internal/listeners/<name>.go` | `init` 注册监听器 |
| `axon make job <Name>` | `internal/jobs/<name>.go` | `init` 注册 topic;`worker` 消费 |
| `axon make notification <Name>` | `internal/notifications/<name>.go` | 实现 `Notification`;直接 Send/SendAsync |
| `axon make policy <Name>` | `internal/policies/<name>.go` | 包内收集,`policies.Bind(app)` 显式装配到 Application-scoped registry |
| `axon make task <Name>` | `internal/tasks/<name>.go` | `init` 注册 cron 任务;provider Apply |
| `axon make migration <Name>` | `database/migrations/<ts>_<name>.sql` | goose Up/Down（旧项目仅有顶层 `migrations/` 时沿用旧目录） |
| `axon make factory <Name>` | `database/factories/<name>.go` | 包内收集,`factories.Bind(app)` 显式装配到 Application-scoped registry |
| `axon make seeder <Name>` | `database/seeders/<name>.go` | 包内收集,`seeders.Bind(app)` 显式装配并注入 app-scoped 依赖 |

- 注册表接线:`internal/events`/`internal/listeners`/`internal/tasks` 由对应的 `EventServiceProvider`/`CronServiceProvider` 绑定;`internal/jobs` 由 `worker` 命令导入;`internal/policies`、`database/factories`、`database/seeders` 由包内收集器登记条目,再由 `AppServiceProvider.Register` 显式调用 `policies.Bind(app)`/`factories.Bind(app)`/`seeders.Bind(app)` 写入 Application-scoped 注册表(不再 blank import,也不写框架全局默认 registry;`seeders.Bind` 注入 app-scoped DB/factory)。根目录 `make` 新增的同类文件在下次启动时自动装配;子目录生成的文件是独立 Go 包,需在模块 Provider/装配处 import 该子包(可空白导入)才会触发 `init`/包初始化。
- 业务装配:`app/providers.go` 定义 `ServiceProvider` 接口并用 `providerList(...)` 聚合 `AppServiceProvider`/`RouteServiceProvider`/`EventServiceProvider`/`CronServiceProvider`;框架内置能力仍由 `bootstrap`(kernel)装配,不在模板里再建容器或两阶段。最小 boot profile 也会顺序执行 Providers,以便注入 DB/路由/任务注册;但只提供轻量依赖(见上节)。
- 需要手动接入的:`provider`(加入 `providerList`)、`command`(`Commands` 切片)、`middleware`(`Middleware()` 返回值),以及 `notification` 在调用处使用。
- `axon make` 共 18 类;`axon make repository` 需先生成对应 model,`axon make test` 需先生成对应 handler(构造依赖变化时同步改测试)。
- 安全保护:生成器拒绝覆盖已有文件(`axon make`)或非空目录(`axon new`);名称必须以字母开头(下划线开头的文件名会被 Go 忽略);`axon make migration` 仍按版本号生成新文件。
- 子目录:除 `migration` 外全部 17 类 Go 生成器支持 `axon make <kind> <dir>/<Name>`(如 `axon make handler admin/User` → `internal/handlers/admin/user.go`, `package admin`;`axon make provider billing/Invoice` → `app/providers/billing/invoice.go`;`axon make middleware billing/Auth` → `app/middleware/billing/auth.go`;`axon make command billing/Sync` → `app/console/billing/sync.go`);多级目录如 `api/v1/User` 的包名为最后一级 `v1`,`test` 与 `handler` 同目录,`repository` 自动导入同 `<dir>` 的 `internal/models/<dir>` 包。目录段须为小写 Go 标识符(字母开头,仅小写字母/数字/下划线,非关键字)。`event`/`listener`/`job`/`policy`/`task`/`factory`/`seeder` 的子目录文件属于独立包,需在模块 Provider/装配处 import 该子包(可空白导入)才会注册。`migration` 保持扁平 `database/migrations/*.sql`(goose 只扫描迁移目录根;旧项目仅有顶层 `migrations/` 时沿用旧目录)。
- 模板带 `examples/` 能力示例包(auth/cache/crypto/notification/queue_event/cron/storage_http/captcha_ws/validation/database/mail_sms/i18n/utils),随 `go build ./...` 编译校验,可按需复制到业务;`config/` 带 `config.go` 注册表与 `payment.go` 业务配置段示例,`payment.toml` / `config.toml [payment]` 合并覆盖默认值。

## 4. 示例与验证

以下示例假设 `axon` CLI 已安装并加入 `PATH`(安装或本地源码构建见上文);`migrate`/`seed`/`routes:list` 使用最小 boot profile 不依赖 Redis,`serve`/`worker`/`token:issue` 等完整命令仍需要 Redis 可达：

```bash
axon new example.com/demo
cd demo
# 发布版 CLI 已写入真实框架版本；若使用本地源码构建的 CLI，已自动写入 replace，无需手工 go mod edit。
go mod tidy && go build ./...
axon build --os linux --arch amd64
go run . routes:list
go run . hello World
go run . token:issue u1 --roles admin
# 长驻命令在单独终端运行，Ctrl+C / SIGTERM 退出：
# go run . serve
# go run . worker
axon make model Tag --fields "name:string"
axon make repository Tag
axon make handler Backup
axon make test Backup
axon make handler admin/User
axon make model billing/Invoice
axon make repository billing/Invoice
axon make event billing/OrderPaid --fields "order_id:string amount:int"
axon make listener OrderPaid
axon make job SendMail
axon make notification OrderPaid
axon make request CreateUser --fields "email:string"
axon make policy Post
axon make task Cleanup
axon make middleware Auth
go build ./...
```

- 脚手架测试:`go test ./scaffold`;端到端验收见 [docs/reviews/2026-12-17-scaffold-make-worker/report.md](../reviews/2026-12-17-scaffold-make-worker/report.md) 与 [docs/reviews/2026-12-17-capability-guide/report.md](../reviews/2026-12-17-capability-guide/report.md)。

## 5. 注意

- `make` 是一次性文件生成,不自动修改路由/Provider 切片(除 init 注册表约定的类别外),生成后按上表接线。
- 生成项目 `go.mod` 由 `axon new` 写入框架版本依赖：本地源码构建的 CLI 自动写入 `replace github.com/yekern/axon => <框架目录>`；发布构建（`go install github.com/yekern/axon/cmd/axon@latest`（或指定版本 tag）或通过 `-ldflags -X github.com/yekern/axon/scaffold.FrameworkVersion=vX.Y.Z` 注入）写入真实版本。若手工创建项目并使用本地框架源码，才需手动加 replace 后 `go mod tidy`。
- `axon make factory` 生成依赖 gofakeit 的代码;若此前 tidy 移除了 gofakeit,需再次 `go mod tidy`。
