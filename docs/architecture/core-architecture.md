# 核心骨架

> 状态：已确认｜日期：2026-12-16
> 关联代码：`app.go`、`support/`、`bootstrap/`、`router/`、`http/`、`cmd/`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无
> 拆分实施：见 [bootstrap.md](bootstrap.md)（T101–T107 目标内部包边界与迁移门禁）
> 路由包整理(T122):公开 `router` 包与全部导出 API/路由物化顺序不变;路径规范化与参数填充迁入 `router/internal/pathmatch`,资源命名/路径 helper 迁入 `router/internal/metadata`;`router.go` 拆出 `router_lifecycle.go`/`router_build.go`,`route.go` 拆出 `resource.go`;group/middleware/name/conflict/Raw+Auth/WebSocket/service injector/health/docs 行为保持不变。

框架的贯穿性骨架：包分层、组合根、扁平装配、生命周期、Context/路由封装、统一响应与 CLI。鉴权见 [auth.md](auth.md)，全局中间件见 [middleware.md](middleware.md)。

## 0. 包分层（依赖方向，防 import cycle）

Go 的 import 是单向 DAG，本文所有设计都遵守这条依赖链（上层可 import 下层，下层禁止 import 上层）：

```
support/                共享值类型：Identity、ContextKey 常量（零依赖）
   ↑
config/ logger/ database/ redis/ cache/ crypt/ auth/ i18n/ session/ validate/ http/ httpclient/ filesystem/ queue/ event/ sms/ mail/ notification/ captcha/ cron/ websocket/ view/ vite/ tracing/ lock/ factory/ seed/   叶子能力包（import support + 三方库；不 import router）
   ↑
router/                 Context + Route + Router + HandlerFunc/MiddlewareFunc + URLGenerator（import gin + support + 部分叶子包）
   ↑
middleware/             全部中间件（import router + 需要的叶子包，构造函数注入依赖）
   ↑
bootstrap/ cmd/ app.go(根包 axon)   组合根（import 全部，r.Use(...) 装配固定顺序、顺序装配内置单例）
```

三条关键推论（对应历次审查的 P0）：

1. **`Context` 的方法只能定义在 `router` 包**（Go 方法必须与类型同包）。跨能力的便捷方法 `Success/Fail/T/Session/BindAndValidate/Render/Can` 全部落在 `router/context_*.go`，由各能力任务**增量添加**（见 §4.2）。
2. **`router` 不 import `middleware`**：固定中间件顺序由 `bootstrap`（组合根）通过 `r.Use()` 装配，`Router` 只提供 `Use/Group` 与鉴权钩子（§4.3）。
3. **`Identity` 放 `support`**（auth 与 router 共用）；`auth` 是叶子包**不 import router**（Policy/Authorizer 只认 `*support.Identity`），`middleware` 单向 import `router`；中间件依赖靠**构造函数注入**，不访问 `c.app`。

## 1. 组合根 `Application`

**贯穿项目的结构体，且是唯一的。** 它是「组合根 + 生命周期管理器」，不是被到处伸手的全局对象。

```go
// app.go（包 axon）
type Application struct {
    name      string
    version   string
    env       string              // 运行模式：local|dev|production
    cfg       *config.Config      // 强类型配置
    logger    *zap.Logger
    router    *router.Router      // 封装后的路由

    db         *database.Manager          // 多数据源管理器
    cache      cache.CacheInterface
    redis      *redis.Client
    jwt        *auth.GuardRegistry        // 多 guard JWT
    authorizer auth.Authorizer
    filesystem *filesystem.Filesystem

    commands  []CommandProvider  // cobra 命令注册（§6）
}
```

**公共访问器**（字段不导出；bootstrap 装配期用 `SetXxx` 写入，运行期只读、无锁）：

```go
func (a *Application) Router() *router.Router
func (a *Application) Config() *config.Config // 内置强类型字段 + 注册业务 Section(业务段运行时覆盖走 Section.Set/SetTemp)
func (a *Application) Logger() *zap.Logger
func (a *Application) DB(name ...string) *gorm.DB  // 无参取默认连接，有参取命名连接
func (a *Application) Database() *database.Manager // 多数据源管理器
func (a *Application) Cache() cache.CacheInterface
func (a *Application) Redis() *redis.Client
func (a *Application) JWT() *auth.GuardRegistry
func (a *Application) Authorizer() auth.Authorizer
func (a *Application) Filesystem() *filesystem.Filesystem
```

边界约束（防上帝对象）：

- **组合阶段**：bootstrap 按依赖顺序构造内置单例并 `SetXxx` 写入；业务 Provider（`func(app *Application) error`）在其后运行，可读访问器、可经 Setter 覆盖默认。
- **服务层**：业务服务通过**构造函数注入**拿到依赖，不持有 `*Application`。
- **请求层**：`*Context` 不持有 `*Application`（避免 `axon`↔`router` 成环）；请求态经 gin 的 KV store 注入（§4.1），便捷方法读 KV。

## 2. 扁平装配（无容器、无两阶段）

对齐 Laravel-for-Go：组合根用**具体字段 + 构造装配**，不用服务容器，不用 `Register/Boot` 两阶段，不用 `Resolve[T]` 泛型解析、别名、循环检测。

```go
// axon 包 —— 业务装配函数
type Provider func(app *Application) error
```

```go
// bootstrap/bootstrap.go —— 内置单例按依赖顺序直接构造，SetXxx 写入 App 字段
func assemble(app *Application, cfg *config.Config, opts Options) error {
    db, _ := database.NewManager(cfg.Database, cfg.Log.SlowSQL)
    db.Validate(ctx); app.SetDatabase(db)

    rc := redis.New(cfg.Redis); rc.Ping(ctx); app.SetRedis(rc)

    c, _ := cache.NewWithDeps(cfg.Cache, cache.Deps{Redis: rc, DB: app.DB(), Env: cfg.App.Env}, opts.CacheDrivers...); app.SetCache(c)

    j, _ := auth.NewGuardRegistry(cfg.JWT, c); app.SetJWT(j)
    app.SetAuthorizer(auth.NewRBACAuthorizer(c, nil, 0, 5*time.Minute))

    fs, _ := filesystem.New(cfg.Storage, cfg.App.URL, opts.FilesystemDrivers...); app.SetFilesystem(fs)
    return nil
}
```

**装配顺序（即拓扑序）**：内置单例由 `assemble` 按依赖顺序直接构造；业务 Provider 在其后运行。

| 顺序 | 能力 | 依赖 | 归属任务 |
|---|---|---|---|
| 1 | config | — | T2 |
| 2 | logger | config | T12 |
| 3 | database | config/logger | T3 |
| 4 | redis | config | T3 |
| 5 | cache | redis/database/config | T3 |
| 6 | jwt + authorizer | config/cache | T5 |
| 7 | filesystem | config | T10 |
| 8 | crypt | config | T16 |
| 9 | httpclient | config/logger | T31 |
| 10 | queue | config/redis | T13 |
| 11 | event | queue | T15 |
| 12 | i18n | config | T17 |
| 13 | validate | i18n | T24 |
| 14 | captcha | cache | T19 |
| 15 | sms | config/logger | T20 |
| 16 | mail | config/logger | T22 |
| 17 | session | cache/crypt | T25 |
| 18 | csrf | session | T26 |
| 19 | view | config/i18n/router/csrf | T33 |
| 20 | cron | redis/logger | T18 |
| 21 | websocket | config/auth/redis | T7 |
| 22 | notification | mail/sms/ws/queue/database | T38 |

- **注入规则**：内置单例由 `assemble` 按顺序构造；业务 Provider（`func(app *Application) error`）经 `Options.Providers` 注入，在其后运行。
- **内置单例始终构造**：DB/Redis/cache/JWT/queue/sms/mail/cron/websocket 等内置单例在 `assemble` 中总会构造并校验（连不上即启动失败）；仅 `view` 在目录不存在时保持 nil，`tracing` 未启用时为 no-op。
- **驱动可扩展**：storage/cache 驱动用接口注入（`Driver` 接口 + `Options.FilesystemDrivers`/`Options.CacheDrivers`）；数据库驱动用 gorm dialector 开放接口。
- **Provider 覆盖与阶段冻结**：Provider 可经 `SetXxx` 覆盖默认能力；内置事件调度器/通知器/session 中间件/追踪包装会在 Provider 之后重新绑定到最终实例；`SetCache` 会同步传播到已构造的 JWT/默认 RBAC/captcha/session/cron 锁，并仅在 Provider 未显式调用 `Notifier.SetDedupStore` 时注入默认通知去重 cache（显式配置不被覆盖），close hook 同时关闭内置实例与覆盖实例。`SetDatabase`/`SetRedis`/`SetCipher`/`SetLogger` 仅替换 app 字段与后续访问者，已构造的 cache/queue/限流器/bus/cookie/session 仍持有装配期实例（需要整体切换请在 Provider 中自行重建或使用配置项/Options）。Provider 完成并 finalize 后 Bootstrap 调用 `app.Seal()`，`serve` 启动时也会 Seal；之后所有依赖 setter 返回带组件名的明确错误并记录日志、不修改运行实例，避免运行期 split-brain。

## 3. Bootstrap 生命周期

```go
// bootstrap/bootstrap.go
func Run(opts Options) error
```

流程固定、可预测：

1. `NewApplication(name, version)` 建立组合根；
2. 加载配置（viper：默认值 → `config.toml` → 环境变量覆盖 → 反序列化到 `config.Config`）；`.env` 仅在本次 Load 期间临时进入进程环境并在返回前精确恢复，不污染后续 Application/子进程；配置格式固定 TOML（服务器上 vim 编辑 YAML 易缩进/格式出错），`--config` 仅指定配置文件路径；按 `app.timezone` 解析并保存到 Application 作用域（数据库连接使用 scoped location/NowFunc；不再写进程全局 `time.Local`），按 `server.trusted_proxies` 设 `gin.SetTrustedProxies`；
3. 启动过程由进程级启动锁串行化；先快照全局运行环境并认领全局 epoch，初始化统一日志（`logger.Init`：按 `app.env` 选 console/prod preset，绑定 gorm/gin 适配器，装配旋转 writer，见 [logger.md](logger.md)；logger 快照持有 sink 所有权，替换时延迟关闭旧 sink 以支持失败回滚且不恢复已关闭 sink）；随后初始化 tracing（`tracing.Init`：`enabled=true` 用 OTLP gRPC exporter，`enabled=false` 不触碰既有 provider；provider 快照/关闭按 generation/owner 校验恢复，shutdown 以 close hook 逆序最后执行）；并挂上失败清理 `defer`（后续任一步失败都跑 close hook + `logger.Sync`，仅当仍拥有全局 epoch 时恢复旧 `time.Local`/gin/logger/tracing/database 状态，不覆盖更新的 Application）；
4. 构建路由骨架：`app.Router()` 建好后，`bootstrap` 按 [middleware.md](middleware.md) §1 的固定顺序 `r.Use(...)` 装配框架中间件（AccessLog→Recovery→RequestID→[Tracing]→CORS→BodyLimit→Lang）；
5. `assemble` 按依赖顺序直接构造内置单例，每建一个资源即注册其 close hook；`assemble` 末尾追加 ip 维度限流（在 Session/CSRF 之前）与 `Session`/`CSRF` 中间件；
6. 框架装配完成后调用 `app.SealCore()` 固定核心依赖；再运行业务 Provider（`func(app *Application) error`）挂业务路由，Provider 不可再替换 database/redis/cache/jwt/authorizer/cipher/logger/config/env/router 等核心依赖（需通过 `bootstrap.Options` 构造期注入）；T93 起非核心 setter（Cookie/Filesystem/HTTPClient/Queue/Mailer/SMS/I18n/Captcha/Session/Cron/Validator/View/WebSocket/Notifier/EventDispatcher）在 Provider 阶段同样返回迁移错误，统一通过 `bootstrap.Options` 构造期注入；只有手动 `axon.NewApplication` 在 `SealCore` 前的旧构造路径保留非核心 setter 兼容。随后对 gorm/queue/httpclient 补 tracing 埋点，并把内置事件调度器/通知器重绑到最终实例；
7. `finalizeRouter` 注入鉴权钩子（§4.3）、user/ip+user 限流（post-auth 槽位，与 `.Auth()` 失败路径共享 IP 回退桶）、WebSocket hub、i18n/validator、per-request 注入与健康检查，并校验路由；
8. 构建 cobra 命令树（内置 `serve`/`migrate`/`routes:list`/`key:generate` + `cmds` 注入的业务命令）；
9. `rootCmd.Execute()`。

失败在启动期即返回错误（缺配置、DB 连不上、Redis 不通、缺 `app.key`），不进入半启动状态。

**启动期安全校验**（`validateConfig` + 各能力 Provider）：`app.env=production` 下拒绝 AutoMigrate、拒绝 sms/mail `driver=log`、要求 `SameSite=None` 配 `Secure`、拒绝 CORS `*`+`AllowCredentials`、`cron` 启用锁（`lock_ttl>0`）时要求多实例缓存后端（redis 或 database，生产为 memory/ristretto 时拒绝）、缺 `app.key` 启动失败、生产使用单实例 cache 时告警。

**优雅关闭（挂接点）**：`serve` 捕获 `SIGINT`/`SIGTERM`，按序收尾：

1. 停止接收新请求——`Router.BeginDrain()` 拒绝新请求(503)，同时并发调用 `WebSocket.CloseWithTimeout` 断开长连接并等待读写泵退出；
2. HTTP `Server.Shutdown` 等待在途请求(最多 `server.shutdown_timeout`)；超时后取消 `BaseContext` 使所有请求 context 取消并 `Server.Close()` 强制关闭连接，再在有界 grace(`min(max(shutdown_timeout, 250ms), 2s)`)内等待 `Router.WaitActive` 覆盖的 HTTP/WS 升级 handler 退出；Session post-handler `Save` 位于 handler 内，因此一定在资源关闭前完成。`WaitActive` 超时不会吞掉错误：清理前记录 error 日志 `http shutdown timed out waiting for active handlers; continuing cleanup`，字段含 `active_handlers`(仍未退出数量)、`grace` 与 `WaitActive` 错误，明确提示资源即将关闭而异常 handler 仍可能访问 DB/Redis；
3. 等待 WebSocket 关闭完成后，逆序执行各 Provider 自注册的 `Close` hook（ws/cache/redis/database/queue/cron 等）；
4. `logger.Sync()` flush 日志。超过 bounded grace 仍未退出的异常 handler 按上述明确超时告警记录后继续清理，避免无限阻塞进程退出（handler 必须尊重 request context 并尽快返回，避免资源关闭后继续访问 DB/Redis）。

关闭 hook 与 readiness probe 由**各自 `Application` 拥有**（`app.OnClose(fn)`、`app.RegisterProbe(name, fn)`、`app.RunProbes()`、`app.Close()`）；bootstrap/assemble 在构造资源时直接挂到当前 app，重复/多应用互不清空。`bootstrap.OnClose` / `bootstrap.RegisterProbe` / `bootstrap.RunCloseHooks` / `bootstrap.RunProbes` 保留为兼容入口：有未关闭的活跃 app 时委托最近启动/正在启动的 `Application`，无活跃 app 或 active app 已调用 `Close()` 时落到独立 fallback lifecycle（包级 shim 不会命中已关闭 app）；多应用代码应使用 `app.*` 方法。所有 hook/probe 拒绝 nil，运行期逐个 recover panic（记录 stack）；`/readyz` 直接调用所属 `app.RunProbes()`，panic probe 作为失败项返回 503 而不击穿连接。close hooks 仍按注册逆序（LIFO）执行并消费一次。

**Application 作用域与进程全局状态契约(T80)**：重叠/并发 `Bootstrap` 仍由启动锁串行化；失败回滚凭全局 epoch/activeApp 指针所有权校验，不覆盖更新的应用。T80a 将时区（`app.Location()` / DB NowFunc 与 MySQL DSN Loc）、env、ID 策略、雪花 node、policy/factory/seeder/cipher scope 绑定到 `Application`（DB Manager/GORM 连接按 scope 应用 `Model.BeforeCreate` ID 生成与时间），bootstrap 不再修改进程全局 `time.Local`；按连接保留各 node 最后 ID 高水位避免 A→B→A 重复 ID。T80b 通过 `bootstrap.Options` 在构造期注入核心依赖（Database/Redis/Cipher/Logger/JWT/Cache/Authorizer），框架装配结束后 `SealCore()` 拒绝 Provider 阶段替换核心依赖，`Seal()` 后拒绝全部 setter。兼容边界：`auth.RegisterPolicy`/`factory.Define`/`seed.Register`/`crypt.Default`/`database.CurrentEnv/IDStrategy/SnowflakeNode`/package logger/tracing 仍保留进程级兼容入口供 init 与旧代码使用，但 Application 自有 Registry/Scope/Cipher/Logger/DB scope 优先；跨 Application 使用 scoped API，不依赖全局默认互相覆盖。

**多 Application 并发运行契约(T92)**:每个 `bootstrap` 构造独立的 `logger.Instance` 与 `tracing.Instance`;请求最外层中间件将本应用 logger 与 tracer provider 注入 request context,AccessLog/Recovery/router 错误按 context 路由,GORM/queue/HTTPClient 埋点在装配时捕获本应用 provider;兼容全局 logger/provider 仅指向最近安装的存活实例,关闭当前实例会回退到仍存活的最近实例,不会关闭其它应用 sink/provider。Gin mode 保持进程级限制:`Bootstrap` 不设置 mode,`serve` 启动时按 env 设置 debug/release;并存 serving 应用 mode 冲突返回明确 `gin mode is process-global` 错误。

## 4. Context 与路由二次封装（权限管理核心）

### 4.1 请求级 Context

嵌入 `*gin.Context`，共享整条中间件链的同一实例。**不持有 `*Application`**，请求态经 gin KV store 注入；`support.ContextKey` 是 `string` 类型别名，常量统一使用保留前缀 `axon:`，业务可直接 `c.Set(support.IdentityKey, ...)` / `c.Get(support.IdentityKey)`。

```go
// router/context.go
type Context struct {
    *gin.Context          // 保留 gin 全部能力（含 Set/Get/MustGet KV）
    router  *Router       // 反查 i18n/validator/baseURL；pool 复用时重置
    mu      sync.Mutex    // 保护 scopes
    scopes  []string      // 本次请求已通过的权限码（缓存，避免重复校验）
}

// 核心方法（只依赖 gin + support/logger）
func (c *Context) RequestID() string             // logger.FromRequestID(c.Request.Context())
func (c *Context) Identity() *support.Identity   // 读 support.IdentityKey；未认证返回 nil
func (c *Context) HasScope(perm string) bool
func (c *Context) AddScope(perm string)
func (c *Context) QueryInt/QueryIntDefault/QueryInt64/ParamInt64/QueryBool
func (c *Context) Input(key) string              // query → body → 路径 按序命中
func (c *Context) URL() *URLGenerator            // nil-router 安全，未绑定 router 时 To 返回 error
func (c *Context) RedirectToRoute(name string, params map[string]string)
```

`mountContext`（链首工厂中间件）创建并挂载唯一 `*Context`，用 `sync.Pool` 复用（`defer Put` 在 `ctx.reset(c)` 之后注册，注入器 panic 也不会泄漏 Context），并把已解析的**服务单例**以 KV 注入（由 bootstrap 提供注入器）：

```go
func (r *Router) mountContext() gin.HandlerFunc {
    return func(c *gin.Context) {
        ctx := r.pool.Get().(*Context)
        defer func() { r.pool.Put(ctx) }()
        ctx.reset(c)
        ctx.router = r
        if r.services != nil {
            r.services(ctx) // bootstrap: support.DBKey/CacheKey/RedisKey/LoggerKey/ConfigKey/AuthorizerKey/CookieKey/ViewKey
        }
        c.Set(support.ContextInstanceKey, ctx)
        c.Next()
    }
}
```

`r.services func(*Context)` 由 bootstrap 装配：`c.Set(support.DBKey, app.DB())`、`support.CacheKey`、`support.RedisKey`、`support.LoggerKey`、`support.ConfigKey`、`support.AuthorizerKey`、`support.CookieKey`、`support.ViewKey`；`Context` 自身不认识这些类型。`support/keys.go` 只保留实际使用的单例/请求键（无重复/废弃常量）。

### 4.2 便捷方法增量归属（Go 方法须在 router 包）

跨能力的便捷方法**全部落在 `router` 包**（方法必须与类型同包），由各能力任务**增量添加**，各自新建 `router/context_*.go`：

| 方法 | 文件 | 归属任务 | 依赖 |
|---|---|---|---|
| `Success/SuccessCursor/Fail/FailWithData/Paginate/CursorPaginate` | `router/context_response.go` | T6 | http |
| `T/Lang/SetLang` | `router/context_i18n.go` | T17 | i18n（`c.router.i18n` + 请求 context 语言） |
| `BindAndValidate` | `router/context_validate.go` | T24 | validate（`c.router.validator`） |
| `Session` | `router/context_session.go` | T25 | session（读 KV `support.SessionKey`，`Get` nil 安全） |
| `Cookies` | `router/context_cookie.go` | T25 | cookie（读 KV `support.CookieKey`） |
| `Render` | `router/context_view.go` | T33 | view（读 KV `support.ViewKey`） |
| `Can` / `CanContext` | `router/context_auth.go` | T36/T77 | auth（读 KV `support.AuthorizerKey` + `support.IdentityKey`；CanContext 透传请求/调用方 ctx 与 `ErrAuthorizerUnavailable`） |

`Session`/`Cookies`/`Render`/`Can` 从 KV 取运行时单例，未注入返回 nil/空；`T`/`BindAndValidate` 使用 Router 持有的 i18n/validator 字段（不再存在未使用的 `I18nKey`/`ValidateKey`/`ScopesKey` KV 常量）。`router` 单向 import 对应叶子包（http/i18n/validate/session 均不 import router，无环）。各任务的「文件」清单**必须包含对应的 `router/context_*.go`**，验收覆盖集成方法。

### 4.3 带元数据的路由 + 鉴权钩子

```go
// router/route.go
type HandlerFunc   func(*Context)
type MiddlewareFunc func(*Context)          // 用 c.Next() 延续，与 gin 心智一致

type Route struct {
    Method      string
    Path        string
    Name        string           // 逻辑名，用于路由清单/权限审计
    Handler     HandlerFunc
    Auth        AuthMode         // none / optional / required
    Permissions []string         // 需要的权限码
    NoCSRF      bool             // 跳过 CSRF（服务端回调等）
    Middleware  []MiddlewareFunc // 路由级中间件
}

type AuthMode int
const ( AuthNone AuthMode = iota; AuthOptional; AuthRequired )
```

链式构建：

```go
protected := r.Group("/api").Auth().Guard("admin") // 组级 Auth+Guard 继承到后续路由
protected.GET("/users", listUsers).Perm("user:list")
protected.POST("/users", createUser).Perm("user:create").Middleware(rateLimit("10/s"))
r.GET("/healthz", healthz)                                  // 匿名
```

**Resource 路由 + Fallback**（借鉴 Laravel Go 的路由优雅点）：

```go
// router/route.go
type ResourceController struct {
    Index   HandlerFunc // GET    /photos
    Create  HandlerFunc // GET    /photos/create（表单页）
    Store   HandlerFunc // POST   /photos
    Show    HandlerFunc // GET    /photos/:id
    Edit    HandlerFunc // GET    /photos/:id/edit（表单页）
    Update  HandlerFunc // PUT/PATCH /photos/:id
    Destroy HandlerFunc // DELETE /photos/:id
}

func (r *Router) Resource(path string, c ResourceController) *ResourceRoute // 未设置的 action 不注册
func (r *Router) Fallback(h HandlerFunc)                                    // 未匹配路由（仅 GET/HEAD，404）
```

- `Resource` 自动带 `.Name()`（`photos.index`/`photos.show`…）与 `:id` 参数（Update 同时注册 PUT/PATCH：PUT 名为 `photos.update`，PATCH 名为 `photos.patch`，保证路由名唯一），返回 `*ResourceRoute` 可继续链式 `.Auth()/.Perm(...)/.Middleware(...)`。不同前缀同末段资源（如 `/api/users` 与 `/admin/users`）后注册者自动使用路径限定名（如 `admin.users.index`），避免路由名冲突。`Group` 的 `Auth/AuthOptional/Guard` 设置会复制到之后注册的路由与子组，路由级 metadata 可覆盖，权限与名称仍按路由注解。
- **Raw 安全契约**：`Route.Raw()` 只允许无状态探针/特殊回调使用，不能同时声明 `.Auth()/.AuthOptional()/.Guard()/.Perm()` 或 route/group middleware；`Router.Build()`/Bootstrap 启动期会返回明确错误，禁止静默丢弃安全元数据。
- **路由物化**：`Router.Build() error` 显式执行路由校验与 gin 注册（重复路由/名称、缺 auth/perm 工厂、Gin 路由树冲突均返回错误），Bootstrap 在 `finalizeRouter` 后调用并作为启动失败返回；`Handler()` 延迟到首次请求前物化路由，避免 Provider 提前获取 Handler 导致 finalizeRouter 追加的 health/auth/docs 路由丢失。构建失败的 Handler 返回 500 而不在请求期 panic。
- 配合 `middleware.MethodOverride`（[middleware.md](middleware.md) §4，经 `Router.UseBeforeRouting` 在路由匹配前改写）让 HTML 表单能 PUT/PATCH/DELETE。
- 路由参数绑模型见 [database.md](database.md) `FromRoute`。

**鉴权钩子（避免 router→middleware 成环）**：`Router` 定义注入点，由 bootstrap 装配 `middleware` 的实现：

```go
// router/router.go
type Router struct {
    ...
    authFactory func(mode AuthMode) MiddlewareFunc       // bootstrap 注入
    permFactory func(perms []string) MiddlewareFunc      // bootstrap 注入
}
func (r *Router) SetAuthFactories(auth, perm func(...) MiddlewareFunc)
```

`buildChain` 里按 `route.Auth/Permissions` 调用这两个工厂插入鉴权/权限中间件；工厂实现（`AuthRequired/Require`）在 [auth.md](auth.md)，由 bootstrap `r.SetAuthFactories(...)` 注入。这样 router 不认识 middleware/auth 的具体实现，只认 `func` 签名。

```go
func (r *Router) buildChain(route Route) []gin.HandlerFunc {
    chain := []gin.HandlerFunc{ r.mountContext() }          // 1) 创建 Context + 注入服务
    chain = append(chain, r.wrapMW(r.global...)...)         // 2) 全局中间件（bootstrap r.Use 注入）
    chain = append(chain, r.wrapMW(r.groups...)...)         // 3) 组中间件
    chain = append(chain, r.wrapMW(route.Middleware...)...) // 4) 路由级
    if route.Auth != AuthNone {                              // 5) 鉴权 + 权限（工厂注入）
        chain = append(chain, r.authFactory(route.Auth))
    }
    if len(route.Permissions) > 0 {
        chain = append(chain, r.permFactory(route.Permissions))
    }
    chain = append(chain, r.wrap(route.Handler))            // 6) 处理器
    return chain
}
```

**内省能力**：`Router.Routes()` 输出全量路由表（含 Name/Auth/Permissions/NoCSRF），供 `routes:list` 与后台权限配置页使用。

### 4.4 URL 生成（具名路由）

```go
// router/url.go
type URLGenerator struct {
    router  *Router
    baseURL string // app.url
}
func (u *URLGenerator) To(name string, params map[string]string) (string, error)
func (u *URLGenerator) ToAbsolute(name string, params map[string]string) (string, error)
```

- 具名路由：`Name → path pattern`（`user.show → /users/:id`），`To` 用 params 填充；未知路由/缺参数报错；`:param` 值拒绝 `/`，`*param` 逐段转义。
- base URL：`app.url`；缺省时用请求 URL scheme(http/https) 与 Host 推导。
- 签名 URL（`Signed`/`Validate`）当前**未实现**（不在此版本契约内）；需要时业务可基于 `crypt.Cipher.HMAC` 自行封装。

## 5. 请求与响应（HTTP 层）

```go
// http/response.go
type Response struct {
    Code       int         `json:"code"`                  // 业务错误码（0=成功）
    Message    string      `json:"message"`
    Data       any         `json:"data,omitempty"`
    Pagination *Pagination       `json:"pagination,omitempty"` // offset 分页信封
    Cursor     *CursorPagination `json:"cursor,omitempty"`     // keyset 分页信封
    ReqID      string            `json:"request_id,omitempty"`
}

type Pagination struct {
    Total    int64 `json:"total"`
    Page     int   `json:"page"`
    PageSize int   `json:"page_size"`
}

type CursorPagination struct {
    Limit      int    `json:"limit"`
    NextCursor string `json:"next_cursor,omitempty"`
    HasMore    bool   `json:"has_more"`
    Total      *int64 `json:"total,omitempty"` // 仅在查询启用 IncludeTotal 时存在
}

// http/errors.go
type Error struct {
    Code    int    // 业务错误码（见下表）
    HTTP    int    // HTTP 状态（0 时按段位默认映射）
    MsgID   string // i18n 消息键（缺省用 Message）
    Message string // 兜底文案
    Err     error  // 底层错误，仅记日志不外泄
    Data    any    // 附加数据（字段错误等）
}

var (
    ErrInternal     = &Error{Code: 10000, HTTP: 500}
    ErrBadRequest   = &Error{Code: 10001, HTTP: 422} // 参数/校验
    ErrUnauthorized = &Error{Code: 10002, HTTP: 401}
    ErrForbidden    = &Error{Code: 10003, HTTP: 403}
    ErrNotFound     = &Error{Code: 10004, HTTP: 404}
    ErrRateLimit    = &Error{Code: 10005, HTTP: 429}
    ErrConflict     = &Error{Code: 10006, HTTP: 409}
)
```

**错误码段位**：`0` 成功；`1xxxx` 框架/通用（10000 内部、10001 参数、10002 未认证、10003 无权限、10004 不存在、10005 限流、10006 冲突）；`2xxxx+` 业务自定义。

**出口**：`Context.Fail(err *Error)` 统一出口——`code` 恒为业务错误码（不是 HTTP 状态）；HTTP 状态由 `Error.HTTP` 或段位映射；`Message` 由 i18n 按 `MsgID` 本地化（[i18n.md](i18n.md)），未命中用 `Error.Message`；`Err` 只进日志。`FailWithData` 带字段错误等附加数据（[validate.md](validate.md)）。`Recovery` 中间件捕获 panic → zap 记栈 → 返回 `ErrInternal` 信封，不泄漏堆栈。

### 5.1 分页

- **offset/page 模式**：请求 query `page`（默认 1）、`page_size`（默认 20，上限 100，超限截断）；响应 `{code:0, data:[...], pagination:{total,page,page_size}}`；`Context.Paginate(page, pageSize int, total int64)` 生成信封。`Repository.List` 同步限制 `PageSize <= 100`。
- **cursor/keyset 模式**：请求 query `limit`（默认 20，上限 100）、`cursor`（上一页 `next_cursor`）；响应 `{code:0, data:[...], cursor:{limit,next_cursor?,has_more,total?}}`；`Context.CursorPaginate(limit, nextCursor, hasMore, total...)` + `Context.SuccessCursor(data, cursor)`。下一页存在时返回不透明 `next_cursor`；`has_more=false` 时清空 `next_cursor`；`total` 仅在调用方传值时出现（对应 `Repository.ListCursor(IncludeTotal:true)`）。
- 两种模式互斥使用；游标分页保证同一排序下不重复/不跳过，排序字段需非空且分页期间稳定，过滤条件与排序必须保持不变。

### 5.2 序列化约定

- JSON camelCase；时间 RFC3339；`omitempty` 省空值。
- 敏感字段（密码、token）`json:"-"` 或脱敏（对齐 [logger.md](logger.md)）。
- 业务模型 → DTO，不直接返回 gorm 模型。

### 5.3 请求输入与绑定

- 类型化 getter（§4.1 核心方法）+ 结构体绑定 `ShouldBind/ShouldBindQuery/ShouldBindUri` + `BindAndValidate`（[validate.md](validate.md)）。
- 文件上传：`c.File(name)` → `storage.Put`（storage 能力，T10）。
- 请求体上限 `server.max_body_bytes`，超限 413（`middleware` 实现，T27）。

## 6. CLI（cobra）

> 实现归属(T106):内建命令与 lazy boot 位于 `bootstrap/internal/cli`,加密迁移工具位于 `bootstrap/internal/reencrypt`;公共 `bootstrap.Run/NewRootCommand` 仅做 facade 委托。

```go
// command.go（库包，供生成项目 import）
type CommandProvider interface {
    // boot 惰性解析组合根：只在命令真正运行时才加载配置/连接，key:generate/help 等无需 boot。
    Register(root *cobra.Command, boot func() (*Application, error)) error
}
```

命令树唯一归属：

| 命令 | 归属任务 | 说明 |
|---|---|---|
| `serve` | T8 | 启动 HTTP + 挂 `public/` 到 `/`（robots/favicon/`.well-known/*`/静态资源） |
| `migrate` / `migrate:rollback` | T8（迁移引擎 T3） | 版本化迁移（database.md） |
| `routes:list` | T8 | 打印路由/权限清单 |
| `docs:generate` | T8 | 根据路由文档元数据与 DTO 生成 OpenAPI 3.0 JSON(`--out`/`--format json`) |
| `key:generate` | T8 | 输出 `.env` 兼容的 `APP_KEY` 与 `JWT_SECRET` 两个独立密钥（旧模板 `config.toml` 仍引用 `${AXON_*}` 时沿用旧名称） |
| `new` | T9 | 脚手架骨架生成 |
| `make` | T9b | 文件生成（18 类构件，见 scaffold.md） |
| `seed` | T28 | 数据填充（factory/seeder） |
| `--version` / `version` | T150 | 输出版本号（发布安装读取 build info 的真实 tag；本地源码构建读取本地 VCS 版本，缺少版本信息时输出 `dev`） |

根命令 `axon` 由 T8 建（`cmd/` 包 + 内置子命令）；`new`/`make`/`seed` 分别由 T9/T9b/T28 注册。业务命令经 `CommandProvider.Register` 注入，享受同一套 app/logger/config。

**业务命令生命周期**：`bootstrap.NewRootCommand` 在业务 `CommandProvider.Register` 完成后，对新增命令树节点（`RunE`/`Run` 及嵌套子命令）统一包装 `defer shutdownBooted()`。业务命令在 `RunE` 中调用 `boot()` 后，无论正常返回还是返回 error，都会执行 close hooks（DB/Redis/queue/cron/logger 轮转等）和 `logger.Sync()`，不泄漏单例资源。脚手架生成项目的 starter 见 `app/console/hello.go`（`axon make command <Name>` 生成同类骨架）。

## 7. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-3 | DI 风格 | 扁平装配：App 具体字段 + Options 注入 + 构造装配 |
| Q-5 | CLI 范围 | 内置 serve/migrate/routes:list/key:generate；new/make/seed 归脚手架/工厂 |
| Q-23 | 包分层 | 单向 DAG：support → 叶子 → router → middleware → bootstrap；Context 方法集中在 router 增量添加 |
| Q-29 | 路由增强 | 借鉴 Laravel Go：Resource 路由（7 CRUD）+ Fallback + MethodOverride + FromRoute 绑模型 |

## 8. 任务

- T1 组合根 + 扁平装配（Application 字段 + 访问器 + Provider func）
- T4 Context + Router 封装（buildChain、链首 Context、Route 元数据、鉴权钩子、Routes()、URL）
- T6 统一响应 + 错误码 + 分页 + Recovery（含 `router/context_response.go`）
- T8 cobra 命令树 + bootstrap.Run + assemble 装配 + 优雅关闭 + 启动校验
- T30 多数据源（`Application.DB(name)/Database()` 访问器）
- T31 HTTP 客户端（`Application.HTTPClient()` 访问器）
- T34 路由增强（Resource/Fallback/MethodOverride/FromRoute）
- T36 Policy（`c.Can`，router/context_auth.go）
