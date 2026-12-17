# 脚手架生成器（`axon new` + `axon make`）

> 状态：已确认｜日期：2026-12-17
> 关联代码：`scaffold/`、`cmd/new.go`、`cmd/make.go`
> 契约：[framework-overview.md](framework-overview.md)
> 取代：无｜被取代：无

## 1. 需求

`axon new <module-path>` 从内嵌模板生成标准业务项目骨架：替换 module 名/应用名，产出 `main.go`、`config.toml`、`.env.example`、`go.mod`、业务 Provider/路由文件。生成的项目不复制框架代码，只 `import "github.com/yekern/axon"`，业务专注 Provider + 路由 + 服务三层。

## 2. 设计

模板用 `embed.FS` 内嵌进框架库（`scaffold/templates/`），模板随框架版本演进；`axon new` 不带参数时列出可用模板。模板内置 `config.example.toml`（全键 + 默认值注释，见 [framework-overview.md](framework-overview.md) §6），生成时复制为项目 `config.toml`——它只做发现/起始模板，运行时合并靠「代码默认值 + 部分覆盖」。

生成的业务项目结构（约定，随模板版本演进）：

```
<project>/
├── go.mod              # module = 用户传入路径
├── main.go             # bootstrap.Run(bootstrap.Options{...})
├── config.toml
├── .env.example
├── app/
│   ├── providers.go    # 业务 Provider：装配 Middleware + 调用 routes.Register
│   ├── middleware.go   # 业务中间件
│   ├── configure.go    # 代码级配置（动态 disks/connections 等）
│   ├── routes/         # 独立路由包（唯一注册入口 routes.Register）
│   │   ├── routes.go   # Register(r)：调用 web / api / 后续自定义分组
│   │   ├── web.go      # Web 路由（HTML 页面/表单/session）
│   │   └── api.go      # /api 路由组（JSON API）
│   └── console/        # 业务 CLI 命令包（CommandProvider，starter hello.go）
├── internal/
│   ├── models/         # gorm 模型
│   ├── services/       # 业务服务（自带 Greeter 构造注入示例）
│   └── handlers/       # 请求处理器（自带 home/ping 示例）
├── database/
│   ├── factories/      # 模型工厂定义（make factory 生成）
│   └── seeders/        # 数据填充（make seeder 生成）
├── locales/            # zh.toml / en.toml
├── public/             # 静态资源 + 域名验证文件（提交进 git；serve 挂到 /，含 .well-known/）
├── views/              # html/template 模板（view.md）
└── migrations/         # 版本化迁移
```

> `public/` 提交进 git（静态资源、验证文件），`storage/` 是运行时数据（git 忽略）——两者生命周期不同，故不合并。

**路由包与 starter 示例**：

- **独立路由包**：`app/routes`（`package routes`）只负责路由注册；`app/providers.go` 负责业务中间件 + `approutes.Register(r)`。web / api / 后续自定义路由（如 `admin.go`、`callbacks.go`）按领域拆文件；项目规模再大时可拆 `routes/web`、`routes/api` 子包，默认模板不预拆。
- **web 示例**：`GET /`（`web.home`）→ `handlers.HomeHandler.Index` → `c.Render("home", nil)`，渲染 `views/home.html`（模板内 `{{t "welcome"}}` 走 i18n）。
- **api 示例**：`/api` 组注册 `GET /api/ping`（`api.ping`，返回 service 生成的问候，演示构造注入）与 `POST /api/echo`（`api.echo`，演示 `c.BindAndValidate` + `validate` tag，失败返回 422 本地化字段错误；公开演示端点无 cookie 鉴权，显式 `.NoCSRF()`，Bearer 鉴权的 API 路由默认自动豁免 CSRF）。
- **starter handler/service**：`internal/handlers/home.go`、`internal/handlers/ping.go`、`internal/services/greeter.go` 与 `make handler` / `make service` 的代码风格一致，新项目打开即有可运行的分层示例。
- **路由命名**：starter 路由统一 `web.home` / `api.ping` / `api.echo`，避免 `URLGenerator` 具名路由冲突；业务新增路由按 `<域>.<动作>` 命名。
- **console 业务命令**：`app/console/hello.go` 实现 `axon.CommandProvider`，注册 `hello [name]` 命令，演示惰性 `boot()` 后访问 app 单例；`app/providers.go` 默认把 `appconsole.NewHello()` 加入 `Commands` 切片。业务命令由 `bootstrap.NewRootCommand` 在注册后自动包装 `defer shutdownBooted()`，命令返回或报错都会执行 close hooks + `logger.Sync()`，不会泄漏 DB/Redis/日志资源。运行 `go run . hello axon` 验证；新增命令用 `axon make command <Name>` 生成 `app/console/<name>.go` 后追加到 `Commands`。

### make 命令（文件生成）

在生成的项目目录内运行（`axon new` 之后），按约定生成单个文件，复用 `new` 的模板引擎与命名转换（lancet `strutil`）：

| 命令 | 生成文件 | 说明 |
|---|---|---|
| `axon make model <Name> --fields "name:string age:int"` | `internal/models/<name>.go` | gorm 结构体 + `gorm`/`json` tag |
| `axon make handler <Name>` | `internal/handlers/<name>.go` | 处理器骨架（构造函数 + `Index`；`BindAndValidate` 校验示例见 starter `ping.go`） |
| `axon make service <Name>` | `internal/services/<name>.go` | 服务骨架（构造函数注入） |
| `axon make provider <Name>` | `app/provider_<name>.go`（`package app`） | Provider 装配函数骨架（`func(app *Application) error`，追加到 `Providers` 切片即可生效） |
| `axon make command <Name>` | `app/console/<name>.go`（`package console`） | 业务命令骨架（`CommandProvider.Register(root, boot)`，追加到 `Commands` 切片即可生效） |
| `axon make migration <Name>` | `migrations/<ts>_<name>.sql`（goose Up/Down 单文件） | 版本化迁移 |
| `axon make middleware <Name>` | `app/middleware/<name>.go` | 中间件骨架 |
| `axon make factory <Name>` | `database/factories/<name>.go` | 模型工厂（Define 骨架 + gofakeit 填充） |
| `axon make seeder <Name>` | `database/seeders/<name>.go` | Seeder 骨架 |

- **命名转换**：`user_order` → 文件 `user_order.go`、类型 `UserOrder`（复用 lancet `strutil`）。
- **model 字段**：`--fields` 解析 `name:type` 生成字段 + tag；支持内置类型与 `time.Time`（自动补 `time` import），其它包限定类型在写文件前报错；外键/关联等复杂字段不自动生成，骨架留 TODO。
- **starter 视图**：模板自带 `views/home.html`（`{{define "content"}}`，含 `{{t "welcome"}}`），保证新项目（默认 `view.dir=./views`）可直接启动并可被 `/` 渲染；`make migration` 为版本号创建独占锁文件，避免并发调用产生重复 goose 版本。
- **可选后续**：`make event`（事件+注册）、`make route`（路由片段）。
- **约束**：`make` 是**一次性文件生成**，不是编译期代码生成（不违背「不用 wire/go:generate」的非目标）；只在已生成的项目目录内运行（检测 `app/`/`internal/` 布局，否则报错）。

## 3. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-1 | 模块定位 | 脚手架生成器（框架库 + `axon new` 模板生成） |
| Q-21 | make 命令 | 文件生成：model/handler/service/provider/command/migration/middleware/factory/seeder 九类，复用 `new` 模板引擎 + lancet 命名转换 |
| Q-22 | 路由组织 | 生成项目使用独立 `app/routes` 包（`routes.go` + `web.go` + `api.go`），`app/providers.go` 只做装配；starter 带 web/api handler 与 service 示例 |
| Q-23 | provider 生成位置 | `make provider <Name>` 生成 `app/provider_<name>.go`（`package app`），追加到 `Providers` 切片即生效，避免 `app/providers/` 子包未接线 |
| Q-36 | 业务命令 | 模板带 `app/console/hello.go` starter，`make command` 生成 `app/console/<name>.go`；业务命令注册后自动 `defer shutdownBooted()`，返回与报错路径都清理单例资源 |

## 4. 任务

- T9 脚手架生成器：内嵌模板 + `axon new` 命令，冒烟「生成 → 编译 → 启动」；生成 `app/routes` 包、`app/console/hello.go` starter、starter web/api handler、service、view
- T9b make 命令：model/handler/service/provider/command/migration/middleware/factory/seeder 九类生成，验收 `axon make model User --fields "name:string"` 生成可编译的 `internal/models/user.go`；`make provider User` 生成 `app/provider_user.go`（`package app`）；`make command Backup` 生成 `app/console/backup.go`

## 5. 验收（路由包 + starter 示例）

| 验收项 | 命令 / 场景 | 预期 |
|---|---|---|
| 模板单测 | `go test ./scaffold` | 通过；生成文件含 `app/routes/{routes,web,api}.go`、`internal/handlers/{home,ping}.go`、`internal/services/greeter.go`、非空 `views/home.html`；`app/routes.go` 不再生成 |
| 生成项目编译 | `axon new example.com/demo` → `go mod tidy` → `go build ./...` | 通过（本地开发需在生成的 `go.mod` 加 `replace github.com/yekern/axon => <框架目录>`） |
| 路由清单 | `go run . routes:list` | 输出 `GET /`、`GET /api/ping`、`POST /api/echo` 及原有 `/healthz` `/readyz` |
| Web 启动与渲染 | `go run . serve` 后 `curl -i http://127.0.0.1:8080/`（`Accept-Language: en`） | 200 `text/html`，包含 `Welcome`（默认语言为中文时包含 `欢迎`） |
| API 示例 | `curl http://127.0.0.1:8080/api/ping?name=axon`；`curl -X POST /api/echo -H 'Content-Type: application/json' -d '{"message":"hi"}'`；缺字段 POST | ping 200 `hello, axon`；echo 200 回显；缺字段 422 且 `code=10001`、`data.message` 本地化 |
| make 命令 | `axon make provider User` | 生成 `app/provider_user.go`（`package app`，`func NewUser(app *axon.Application) error`）且项目仍可编译 |
| Console starter | `go run . hello World` | 输出 `hello, World (app=demo env=local)`;命令结束后 close hooks 执行(无资源泄漏) |
| make command | `axon make command Backup` | 生成 `app/console/backup.go`(`package console`，含 `Register(root, boot)` 与 `boot()`)且项目仍可编译 |
