# 生成项目目录结构与扩展位置

> 状态:已确认|日期:2026-12-17
> 关联代码:`scaffold/templates/`、`app.go`、`bootstrap/`、`router/`、`cmd/`
> 契约:[core-architecture.md](../architecture/core-architecture.md)、[scaffold.md](../architecture/scaffold.md)
> 取代:无|被取代:无

`axon new <module-path>` 生成的业务项目不复制框架代码，只 `require github.com/yekern/axon`。本文说明生成目录中每个位置负责什么、请求如何流动，以及新增功能应改哪些文件。

## 1. 生成项目目录总览

```text
demo/
├── main.go                         # 入口：bootstrap.Run(bootstrap.Options{Name, Version, Providers, Commands, Configure, ConfigSections})
├── go.mod                          # module example.com/demo; require github.com/yekern/axon
├── go.sum
├── config.toml                     # 完整注释配置（默认值可运行；TOML；可含 [<section>] 覆盖业务段）
├── config/                         # 业务类型化配置段（config.go 注册表 + payment.go 示例；init 自动注册）
├── .env                            # 本地密钥（gitignored；启动自动加载）
├── .env.example                    # 环境变量样例
├── .gitignore                      # 忽略 dist/、bin/、/storage/、.env、二进制/测试覆盖率、vendor/go.work、IDE/OS（保留 .env.example）
├── README.md                       # 生成项目的命令/能力速查
├── AGENTS.md                       # AI 编码助手项目指南（`axon agent:init --force` 可更新）
│
├── app/                            # 业务组合与接线（根包只保留组装）
│   ├── providers.go                # ServiceProvider 接口 + providerList(...) 聚合 + Commands
│   ├── providers/                  # 业务 Provider 子包（package providers）
│   │   ├── app.go                  # AppServiceProvider：Bind factories/seeders/policies 到 Application-scoped 注册表
│   │   ├── routes.go               # RouteServiceProvider：业务中间件 + routes.Register
│   │   ├── events.go               # EventServiceProvider：事件构造器 + 监听器绑定
│   │   └── cron.go                 # CronServiceProvider：internal/tasks 应用到 app.Cron()
│   ├── middleware.go               # 业务中间件列表组装 Middleware()（make middleware 生成到 app/middleware/）
│   ├── configure.go                # 代码级配置（动态 disks/connections 等）
│   ├── routes/
│   │   ├── routes.go               # Register(r)：调用 web/api/ws 分组注册
│   │   ├── web.go                  # Web 路由：/（home）、/prefs（session/cookie/CSRF）
│   │   ├── api.go                  # JSON API：/api/ping、/api/echo、/api/me（JWT）
│   │   └── ws.go                   # 受保护 WebSocket：/ws（subprotocol JWT）
│   └── console/                    # 业务 CLI 命令
│       ├── hello.go                # hello 示例命令
│       ├── token.go                # token:issue 演示 JWT 签发（production 需 --force）
│       └── worker.go               # worker：消费事件桥/通知/注册 job
│
├── internal/                       # 业务实现
│   ├── models/post.go              # gorm 模型（嵌入 database.Model）
│   ├── repositories/post.go        # 仓储（基于 database.Repository[models.Post]）
│   ├── services/                   # 业务服务（starter Greeter，构造注入示例）
│   ├── handlers/                   # HTTP handler（home/ping/auth）
│   ├── requests/                   # 请求 DTO（BindAndValidate）
│   ├── events/                     # 事件定义 + 注册表（init 注册）
│   ├── listeners/                  # 事件监听器 + 注册表（init 注册）
│   ├── jobs/                       # 队列 job + 注册表（worker 导入）
│   ├── notifications/              # 通知定义（Notification 接口实现）
│   ├── policies/                   # 资源级授权 Policy（init 注册）
│   └── tasks/                      # cron 任务注册表（CronServiceProvider 应用）
│
├── database/
│   ├── factories/                  # 模型工厂 + init 注册
│   ├── seeders/                    # 数据填充 + init 注册
│   └── migrations/                 # goose SQL 迁移（starter 00001_create_posts.sql）
├── views/                          # html/template 页面（home.html/prefs.html）
├── locales/                        # i18n TOML 语言包（zh.toml/en.toml）
├── public/                         # 静态文件（robots.txt 等；随仓库提交）
├── examples/                       # 各能力函数级示例（随 go build 编译，不注册路由）
└── storage/                        # 运行时数据（sqlite/上传/日志；.gitignore 忽略）
```

> `app/console/token.go` 与 `worker.go` 通过 `bootstrap.Options.Commands`（`[]axon.CommandProvider`）注册；`hello.go` 同样在其中。`internal/{events,listeners,tasks}` 使用包内注册表并通过 `app/providers` 的 `EventServiceProvider`/`CronServiceProvider` 绑定；`internal/policies` 与 `database/{factories,seeders}` 通过包内收集器登记后由 `AppServiceProvider.Register` 显式 `Bind(app)` 到 Application-scoped 注册表（不依赖 blank import）；`Providers`/`Commands`/`Middleware` 本身是显式列表，不做 `init` 自动注入。

## 2. 启动与请求链路

### 2.1 启动阶段

```text
main.go
  -> bootstrap.Run(bootstrap.Options{...})
     -> 解析 --config / 命令
     -> serve 命令惰性 boot()
        -> config.Load：内置默认/config.toml/.env+AXON_* + 业务段(Go 默认 < config.toml [section] < <section>.toml < AXON_<SECTION>_* < 运行时 Set/SetTemp)
        -> Options.Configure（可补充框架内置动态 map 配置）
        -> validateConfig / logger.Init / gin mode / timezone / tracing
        -> createRouter：router.NewRouter(app.url) + SetMaxBodyBytes
        -> assemble：按固定顺序构造内置能力（cipher、cookie、database、redis、cache、jwt/authorizer、filesystem、httpclient、queue、event、i18n、validator、captcha、sms、mail、限流、session、view、cron、websocket、notifier）
        -> 运行 app.Providers（按 providerList 顺序）
        -> finalizeRouter：auth/permission、user 维度限流、ws、i18n/validator、请求注入、health 路由
        -> validateRoutes：重复路由/路由名、未知 JWT guard
     -> serve：启动 cron、HTTP server、静态文件 wrapper
```

`bootstrap` 是框架 **kernel**：内置能力的装配顺序、覆盖和关闭顺序由它保证。业务通过 Provider 在“内置能力已就绪”之后挂路由/接线；T80b/T93 后核心与非核心能力均只能通过 `bootstrap.Options` 构造期注入，Provider 阶段所有 setter 都会返回错误；手动 `axon.NewApplication` 在 `SealCore` 前的旧构造路径仍保留非核心 setter 兼容。`Seal()` 后全部冻结。多 Application 使用 `app.PolicyRegistry()/Factories()/Seeders()/CryptScope()/Location()` 避免全局默认串扰。详见 [core-architecture.md](../architecture/core-architecture.md) 与 [bootstrap-config.md](bootstrap-config.md)。

### 2.2 请求处理链（自上而下）

```text
静态资源 wrapper（public/；GET/HEAD，路径逃逸与 symlink 根外逃逸拒绝）
  -> Router.Handler
     -> 预路由 MethodOverride（受限读取请求体）
     -> maxBody 守卫（已知 Content-Length 超限返回 413；未知长度用 http.MaxBytesReader 限读）
     -> mountContext（复用 *router.Context）
     -> AccessLog -> Recovery -> RequestID -> [Tracing] -> CORS -> BodyLimit -> Lang
     -> RateLimit（ip 维度，位于 Session/CSRF 之前）
     -> Session -> CSRF
     -> 业务全局中间件（r.Use）
     -> Group 中间件 -> Route 中间件
     -> Auth / Permission（策略/权限码）
     -> RateLimit（user/ip+user，post-auth；鉴权失败路径共享 IP 回退桶）
     -> Handler
        -> JSON 统一 envelope（c.Success / c.Fail / c.FailWithData）或模板渲染（c.Render）
```

健康检查 `GET /healthz`、`GET /readyz` 是 `Raw` 路由，绕过全局中间件；`/readyz` 运行 database/redis/queue/cron 探针（内置探针各自限时 2s）。

## 3. ServiceProvider 组织与扩展

生成项目提供一层很薄的 `ServiceProvider` 约定（见 `app/providers.go`）：

```go
type ServiceProvider interface {
	Register(app *axon.Application) error
}

var Providers = providerList(
	appproviders.AppServiceProvider{},
	appproviders.RouteServiceProvider{Middleware: Middleware},
	appproviders.EventServiceProvider{},
	appproviders.CronServiceProvider{},
)
```

- **框架 kernel 不放到这里**：DB/Redis/cache/JWT/cron 等内置能力的构造与关闭仍由 `bootstrap` 负责；`app/providers.go` 只聚合业务接线，不引入容器或 Register/Boot 两阶段。
- **顺序确定**：`providerList(...)` 按书写顺序执行，事件/任务/路由都在内置能力之后。
- **自定义 provider**：`axon make provider User` 生成 `app/providers/user.go`（`package providers`）的 `UserServiceProvider` 骨架，实现 `Register(app *axon.Application) error` 后，在 `app/providers.go` import 生成包并把 `providers.UserServiceProvider{}` 加入 `providerList(...)` 即可。
- **依赖注入方式**：直接读 `app.DB()`、`app.Cache()`、`app.Queue()`、`app.Router()`、`app.Cron()` 等，或创建自己的 service 并在 handler 构造时传入；无需反射容器。
- **覆盖默认能力（T93 构造期 Options）**：Provider 内不应再调用 `app.SetMailer/SetSMS/SetQueue/...`；Provider 阶段这些非核心 setter 会返回明确迁移错误（提示改用 `bootstrap.Options`）。请通过 `Options.Cookie/Filesystem/HTTPClient/Queue/Mailer/SMS/I18n/Captcha/Session/Cron/Validator/View/WebSocket/Notifier/EventDispatcher` 注入；内置 consumer/middleware 会在构造后续使用最终实例。手动 `axon.NewApplication` 在 `SealCore` 前的兼容构造路径仍可调用非核心 setter；`Seal()` 后全部 setter 冻结。
- **SetCache 与通知 dedup**：`SetCache` 在 Provider 阶段同步更新内置 JWT/RBAC/captcha/session/cron，并在 Provider**未显式调用** `Notifier.SetDedupStore` 时注入默认 cache；显式 `SetDedupStore(custom, ttl)`（包括 `SetDedupStore(nil, 0)` 关闭）优先，后续 `SetCache` 不会覆盖它。
- **依赖注入边界（T93）**：`SetDatabase`、`SetRedis`、`SetCipher`、`SetLogger` 等核心 setter 与上述非核心 setter 均不支持在 Provider 阶段替换；需要整体切换请使用 `bootstrap.Options` 构造期注入或 `Options.Configure`/配置文件。

## 4. 新增功能该改哪

| 要新增/修改 | 放置位置 | 接线方式 |
|---|---|---|
| 页面/API/WS 路由 | `app/routes/*.go`（`web.go`/`api.go`/`ws.go` 或新建 `admin.go` 等） | 在 `routes.Register(r)` 中调用各分组；`app/providers` 的 `RouteServiceProvider` 已自动调用；`.Auth()`/`.Perm()`/`.Name()` 链式声明 |
| 业务中间件 | `app/middleware.go`（根组装）或 `axon make middleware Auth` 生成 `app/middleware/auth.go` | 在 `app/middleware.go` import 生成包并加入 `Middleware()` 返回值；`app/providers.go` 将 `Middleware` 注入 `RouteServiceProvider`，后者注册到 `r.Use` |
| 服务/业务逻辑 | `internal/services/`（`axon make service Post`） | 在 handler 构造函数注入；或 Provider 内构造 |
| Handler | `internal/handlers/`（`axon make handler Post`） | 在路由文件中绑定方法 |
| 请求 DTO/校验 | `internal/requests/`（`axon make request CreatePost --fields ...`） | handler 内 `in.Bind(c)`（内部 `BindAndValidate`，失败 422 本地化字段错误） |
| 模型/仓储/迁移 | `internal/models/`、`internal/repositories/`、`database/migrations/` | `axon make model/repository/migration`；模型嵌入 `database.Model`；生产迁移需先 `migrate` |
| 事件/监听器 | `internal/events/`、`internal/listeners/` | `axon make event/listener` 生成 `init` 注册文件；`EventServiceProvider` 绑定到 dispatcher |
| 队列 Job | `internal/jobs/`（`axon make job SendMail`） | 在注册表 `init` 注册；`worker` 命令自动消费；实现幂等 |
| 通知 | `internal/notifications/`（`axon make notification OrderPaid`） | 实现 `notification.Notification`；通过 `app.Notifier().Send/SendAsync` 调用 |
| 定时任务 | `internal/tasks/`（`axon make task Cleanup`） | 在 `init` 注册；`CronServiceProvider` 调用 `tasks.Apply(app.Cron())`；`serve` 启动调度；多实例靠共享 cache 的 leader 租约防重 |
| Policy（资源级授权） | `internal/policies/`（`axon make policy Post`） | `init` 调用 `auth.RegisterPolicy`；`app/providers.go` blank import 包 |
| 工厂/填充 | `database/factories/`、`database/seeders/` | `init` 注册；`AppServiceProvider` 注入 `seeders.DB`；`seed` 命令执行 |
| 业务命令 | `app/console/`（`axon make command Sync`） | 追加到 `app/providers.go` 的 `Commands` 切片；实现 `CommandProvider.Register(root, boot)`，需要应用时调用 `boot()` |
| 业务 Provider | `app/providers/<name>.go`（`axon make provider Foo`） | 实现 `Register(*axon.Application) error`，在 `app/providers.go` import 生成包并加入 `providerList(...)` |
| 代码级配置 | `app/configure.go`（`Options.Configure`） | 仅用于配置文件中不便表达的动态 map/环境逻辑；返回值覆盖已加载配置 |
| 配置值/密钥 | `config/*.go` 类型定义 + `config.toml` / `<section>.toml` / `.env` / 环境变量 `AXON_*` | 业务段合并与运行时覆盖见 [configuration.md](configuration.md)；`.env` 启动自动加载且已忽略提交 |
| 页面与静态资源 | `views/`、`public/` | 模板用 `c.Render`；静态文件由 `serve` 的 `staticHandler` 提供；Vite 构建产物放 `public/build`（见 [view-vite.md](view-vite.md)） |
| 语言包 | `locales/` | 与 `[i18n] languages` 配套；缺失/格式错启动失败 |

## 5. 生成器命令对应文件

完整 18 类 `axon make` 见 [cli-scaffold.md](cli-scaffold.md)。核心约定：

- 所有生成命令都在**生成项目根目录**执行，不自动修改除 registry/模板约定外的文件（`provider` 需要你加入 `providerList`；`command`/`middleware` 加入对应列表）。
- 已存在文件名会被拒绝覆盖（`migration` 自动取下一个版本号）；`_` 开头或非法标识符名字会被拒绝。
- 自动注册的 registry：`internal/{events,listeners,jobs,policies,tasks}`、`database/{factories,seeders}`；其他接线显式进行，便于阅读顺序。

## 6. 框架仓库目录（与生成项目的区别）

本仓库是**框架源码**，不是业务项目：

```text
axon-framework/
├── cmd/                 # axon CLI（new/make + bootstrap 内置命令）
├── app.go / app_*.go    # Application 与能力 getter/setter
├── bootstrap/           # 组合根、装配、serve、migrate/seed、key:generate
├── router/ middleware/  # HTTP 路由与中间件
├── auth/ session/ csrf/ cookie/ crypt/ validate/ captcha/
├── database/ cache/ redis/ lock/ queue/ event/ notification/ cron/
├── filesystem/ mail/ sms/ http/ httpclient/ i18n/ view/ vite/ websocket/
├── factory/ seed/ logger/ tracing/
├── config/ scaffold/ testutil/
├── docs/                # architecture（设计契约）/ manual（使用手册）/ project / reviews
└── examples 位于 scaffold/templates/examples/
```

框架包职责与依赖方向见 [framework-overview.md](../architecture/framework-overview.md)；核心装配与路由/权限设计见 [core-architecture.md](../architecture/core-architecture.md)。
