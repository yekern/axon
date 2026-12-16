# 核心骨架

> 状态：已确认｜日期：2026-12-16
> 关联代码：`app.go`、`support/`、`container/`、`bootstrap/`、`router/`、`http/`、`cmd/`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

框架的贯穿性骨架：包分层、组合根、容器、生命周期、Context/路由封装、统一响应与 CLI。鉴权见 [auth.md](auth.md)，全局中间件见 [middleware.md](middleware.md)。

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
bootstrap/ cmd/ app.go(根包 axon)   组合根（import 全部，r.Use(...) 装配固定顺序、注册内置 Provider）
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
    mu        sync.RWMutex
    name      string
    version   string
    env       string              // 运行模式 = cfg.Env：local|dev|production（派生 gin mode/日志 preset，见 overview §6）
    config    *viper.Viper
    cfg       *config.Config      // 强类型配置
    logger    *zap.Logger
    container *container.Container
    router    *router.Router      // 封装后的路由
    engine    *gin.Engine
    db        *gorm.DB
    cache     cache.CacheInterface
    redis     *redis.Client
    jwt       *auth.JWTManager
    ws        *websocket.Manager
    rootCmd   *cobra.Command
    providers []container.Provider
    commands  []CommandProvider  // cobra 命令注册（§6）
    booted    bool
}
```

**公共访问器**（Provider/命令/业务代码通过窄接口取单例，字段本身不导出）：

```go
func (a *Application) Router() *router.Router
func (a *Application) Container() *container.Container
func (a *Application) Config() *config.Config
func (a *Application) Logger() *zap.Logger
func (a *Application) DB(name ...string) *gorm.DB  // 无参取默认连接，有参取命名连接
func (a *Application) Database() *database.Manager // 多数据源管理器
func (a *Application) Cache() cache.CacheInterface
func (a *Application) Redis() *redis.Client
func (a *Application) HTTPClient() *httpclient.Client
func (a *Application) JWT() *auth.JWTManager
func (a *Application) Resolve[T any](name string) (T, error)  // 容器解析快捷方式
```

边界约束（防上帝对象）：

- **Provider / 组合阶段**：Provider 通过 `Register(app)` 拿到 `*Application`，把单例 `Bind` 进容器；`Boot(app)` 时 `Resolve` 出依赖手动装配。
- **服务层**：业务服务通过**构造函数注入**拿到依赖，不持有 `*Application`。
- **请求层**：`*Context` 不持有 `*Application`（避免 `axon`↔`router` 成环）；请求态经 gin 的 KV store 注入（§4.1），便捷方法读 KV。

## 2. Providers 容器（手动 DI，不用 Wire）

```go
// container/provider.go
type Provider interface {
    Name() string
    Register(app *Application) error   // 绑定工厂/单例到容器（不解析）
    Boot(app *Application) error       // 全部注册完成后：解析 + 装配 + 预热
}
```

```go
// container/container.go
type Container struct {
    mu        sync.RWMutex
    bindings  map[string]Definition
    instances map[string]any
    resolving map[string]bool        // 循环依赖检测
}

type Definition struct {
    resolve func(*Container) (any, error)
    shared  bool                     // true=单例 false=每次新建
    aliases []string
}

func (c *Container) Singleton(name string, factory any) error
func (c *Container) Transient(name string, factory any) error
func (c *Container) Instance(name string, v any) error
func (c *Container) Alias(alias, target string)
func Resolve[T any](c *Container, name string) (T, error)
```

装配方式（务实混合，见 Q-3）：

- Provider 在 `Register` 阶段 `Singleton("db", newDB)` / `Singleton("cache", newCache)`；
- `Boot` 阶段用 `Resolve[*gorm.DB]` 取出 DB，注入依赖它的服务构造器，再 `Instance` 回容器；
- 懒解析：单例在首次 `Resolve` 时才构建；`Boot` 末尾 `MustResolve` 预热关键单例（DB/Redis）以便启动即失败。

**内置 Provider 归属**：每个能力包暴露 `Provider()` 返回自己的 `container.Provider`；`bootstrap/builtins.go` 按固定顺序 import 并注册它们（见下表）。该文件由各能力任务**增量追加**（T8 建文件 + 注册阶段 0–2 的 provider，阶段 4 各能力任务追加自己的行）。固定顺序（顺序即拓扑，靠懒解析兜底）：

| 顺序 | Provider | 容器 key | 依赖 | 归属任务 |
|---|---|---|---|---|
| 1 | config | — | — | T2 |
| 2 | logger | `logger` | config | T12 |
| 3 | tracing | `tracer` | config/logger | T39 |
| 4 | database | `database` | config/logger（tracing 可选） | T3 |
| 5 | redis | `redis` | config | T3 |
| 6 | cache | `cache` | redis/config | T3 |
| 7 | crypt | `crypt` | config | T16 |
| 8 | jwt | `jwt` | config/cache | T5 |
| 9 | authorizer | `authorizer` | cache/database | T5 |
| 10 | http | `router` | config/logger | T6 |
| 11 | httpclient | `httpclient` | config/logger（tracing 可选） | T31 |
| 12 | storage | `filesystem` | config | T10 |
| 13 | queue | `queue` | config/redis（tracing 可选） | T13 |
| 14 | event | `dispatcher` | queue | T15 |
| 15 | i18n | `i18n` | config | T17 |
| 16 | validate | `validator` | i18n | T24 |
| 17 | captcha | `captcha` | cache | T19 |
| 18 | sms | `sms` | config/logger | T20 |
| 19 | mail | `mail` | config/logger | T22 |
| 20 | session | `session` | cache/crypt | T25 |
| 21 | csrf | `csrf` | session | T26 |
| 22 | view | `view` | config/i18n/router/csrf | T33 |
| 23 | cron | `scheduler` | redis/logger | T18 |
| 24 | websocket | `ws` | config/auth/redis | T7 |
| 25 | notification | `notifier` | mail/sms/ws/queue/database | T38 |

- **注入规则**：`bootstrap.Run(name, version, providers, cmds)` 的 `providers` 只放业务 Provider；框架按上表顺序**前置注入**内置 Provider，用户不重复注册。
- **能力可选**：内置 Provider 由 `builtins.go` 显式注册；对应配置段未启用（如 `[cron] enabled=false`）时 Provider 的 `Boot` 直接返回 nil（no-op），不解析、不连接。
- **两阶段**：全部 Provider 先按序 `Register`（绑定），再按序 `Boot`（解析+装配+预热）。

## 3. Bootstrap 生命周期

```go
// bootstrap/bootstrap.go
func Run(name, version string, providers []container.Provider, cmds []CommandProvider) error
```

流程固定、可预测：

1. `NewApplication(name, version)` 建立组合根；
2. 加载配置（viper：默认值 → `config.toml` → 环境变量覆盖 → 反序列化到 `config.Config`）；配置格式固定 TOML（服务器上 vim 编辑 YAML 易缩进/格式出错），`--config` 仅指定配置文件路径；按 `app.timezone` 设 `time.Local`，按 `server.trusted_proxies` 设 `gin.SetTrustedProxies`；
3. 初始化统一日志（`logger.Init`：按 `app.env` 选 console/prod preset，绑定 gorm/gin 适配器，装配旋转 writer，见 [logger.md](logger.md)）；
4. 依次 `Register` 所有内置 Provider（`builtins.go` 固定顺序）＋业务 Provider；
5. 依次 `Boot` 所有 Provider（容器解析 + 装配 + 预热）；
6. 构建路由：`app.Router()` 建好后，`bootstrap` 按 [middleware.md](middleware.md) §1 的固定顺序 `r.Use(...)` 装配框架中间件 + 注入鉴权钩子（§4.3）；业务 Provider 在 Boot 里挂业务路由；
7. 构建 cobra 命令树（内置 `serve`/`migrate`/`routes:list`/`key:generate` + `cmds` 注入的业务命令）；
8. `rootCmd.Execute()`。

失败在启动期即返回错误（缺配置、DB 连不上、Redis 不通、缺 `app.key`），不进入半启动状态。

**启动期安全校验**（`bootstrap.validate(app)`，集中在 T8）：`app.env=production` 下拒绝 AutoMigrate、拒绝 sms/mail `driver=log`、要求 `SameSite=None` 配 `Secure`、拒绝 CORS `*`+`AllowCredentials`、`cron` 启用锁（`lock_ttl>0`）时要求 `[cache] driver=redis`、缺 `app.key` 启动失败、多实例共享能力（session/验证码/权限/队列/锁）用 `memory` cache 时告警/拒绝。

**优雅关闭（挂接点）**：`serve` 捕获 `SIGINT`/`SIGTERM`，按序收尾：

1. 停止接收新请求——HTTP `Server.Shutdown`（等待 `server.shutdown_timeout`，超时强制退出）；
2. 逆序执行各 Provider 自注册的 `Close` hook（queue `Close`、cron `Stop`、ws 断开等在各自 Provider 里注册）；
3. 关闭长连接——WebSocket 发关闭帧；
4. `logger.Sync()` flush 日志。

关闭 hook 与 readiness probe 是**通用注册接口**（`bootstrap.OnClose(fn)`、`bootstrap.RegisterProbe(name, fn)`），由各能力 Provider 在 `Boot` 里注册，bootstrap 只负责触发。这样 T8 不硬依赖 queue/cron（P1-5），DB/Redis 探针在 T8 内建，queue/cron 探针由 T13/T18 各自注册。

## 4. Context 与路由二次封装（权限管理核心）

### 4.1 请求级 Context

嵌入 `*gin.Context`，共享整条中间件链的同一实例。**不持有 `*Application`**，请求态经 gin KV store（`c.Set/c.Get/c.MustGet`，随嵌入提升）注入；类型定义与 `support.ContextKey` 常量在 `support` 包。

```go
// router/context.go
type Context struct {
    *gin.Context              // 保留 gin 全部能力（含 Set/Get/MustGet KV）
    mu      sync.Mutex
    reqID   string
    data    map[string]any     // 请求级临时数据
    scopes  []string           // 本次请求已通过的权限码（缓存，避免重复校验）
}

// 核心方法（T4 交付，只依赖 gin + support）
func (c *Context) RequestID() string
func (c *Context) Identity() *support.Identity   // 读 KV；未认证返回 nil
func (c *Context) HasScope(perm string) bool     // 本请求是否已通过某权限（去重）
func (c *Context) AddScope(perm string)          // 记录已通过的权限
func (c *Context) QueryInt(key) (int, error)
func (c *Context) QueryIntDefault(key, def int) int
func (c *Context) QueryInt64(key) (int64, error)
func (c *Context) ParamInt64(key) (int64, error)
func (c *Context) QueryBool(key) (bool, error)
func (c *Context) Input(key) string              // query → body → 路径 按序命中
func (c *Context) URL() *URLGenerator            // 具名路由（§4.4）
func (c *Context) RedirectToRoute(name string, params map[string]string)
```

`mountContext`（链首工厂中间件）创建并挂载唯一 `*Context`，用 `sync.Pool` 复用，并把已解析的**服务单例**以 KV 注入（由 bootstrap 提供注入器）：

```go
func (r *Router) mountContext() gin.HandlerFunc {
    return func(c *gin.Context) {
        ctx := r.pool.Get().(*Context)
        ctx.reset(c)
        r.services(ctx)          // bootstrap 注入：c.Set("db", app.DB())、c.Set("cache", …) 等
        c.Set(ctxKey, ctx)
        defer func() { r.pool.Put(ctx) }()
        c.Next()
    }
}
```

`r.services func(*Context)` 由 bootstrap 装配（组合根把 `app.DB()`/`app.Cache()`/`app.Logger()`/`app.Config()` 等塞进每个请求的 KV），`Context` 自身不认识这些类型。

### 4.2 便捷方法增量归属（Go 方法须在 router 包）

跨能力的便捷方法**全部落在 `router` 包**（方法必须与类型同包），由各能力任务**增量添加**，各自新建 `router/context_*.go`：

| 方法 | 文件 | 归属任务 | 依赖 |
|---|---|---|---|
| `Success/Fail/FailWithData/Paginate` | `router/context_response.go` | T6 | http |
| `T/Lang` | `router/context_i18n.go` | T17 | i18n（读 KV `i18n` + 语言） |
| `BindAndValidate` | `router/context_validate.go` | T24 | validate |
| `Session` | `router/context_session.go` | T25 | session |
| `Render` | `router/context_view.go` | T33 | view（读 KV `view`） |
| `Can` | `router/context_auth.go` | T36 | auth（读 KV `authorizer` + `support.Identity`） |

每个方法从 KV 取单例（如 `c.Session()` = `c.MustGet(support.SessionKey).(*session.Manager).From(c)`），`router` 单向 import 对应叶子包（http/i18n/validate/session 均不 import router，无环）。各任务的「文件」清单**必须包含对应的 `router/context_*.go`**，验收覆盖集成方法。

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
r.GET("/api/users", listUsers).Auth().Perm("user:list")
r.POST("/api/users", createUser).Auth().Perm("user:create").Middleware(rateLimit("10/s"))
r.GET("/healthz", healthz)                                  // 匿名
```

**Resource 路由 + Fallback**（借鉴 Laravel Go 的路由优雅点）：

```go
// router/route.go
type ResourceController struct {
    Index   HandlerFunc // GET    /photos
    Create  HandlerFunc // GET    /photos/create（表单页）
    Store   HandlerFunc // POST   /photos
    Show    HandlerFunc // GET    /photos/{id}
    Edit    HandlerFunc // GET    /photos/{id}/edit（表单页）
    Update  HandlerFunc // PUT/PATCH /photos/{id}
    Destroy HandlerFunc // DELETE /photos/{id}
}

func (r *Router) Resource(path string, c ResourceController) *Router // 未设置的 action 不注册
func (r *Router) Fallback(h HandlerFunc)                             // 未匹配路由（仅 GET/HEAD，404）
```

- `Resource` 自动带 `.Name()`（`photos.index`/`photos.show`…）与 `{id}` 参数，可继续链式 `.Auth().Perm(...)`。
- 配合 `middleware.MethodOverride`（[middleware.md](middleware.md) §5）让 HTML 表单能 PUT/PATCH/DELETE。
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

### 4.4 URL 生成（具名路由 + 签名 URL）

```go
// router/url.go
type URLGenerator struct {
    router  *Router
    baseURL string // app.url
}
func (u *URLGenerator) To(name string, params map[string]string) (string, error)
func (u *URLGenerator) ToAbsolute(name string, params map[string]string) (string, error)
func (u *URLGenerator) Signed(name string, params map[string]string, ttl time.Duration) (string, error)
func (u *URLGenerator) Validate(path string) error
```

- 具名路由：`Name → path pattern`（`user.show → /users/:id`），`To` 用 params 填充；未知路由/缺参数报错。
- 签名 URL：`Signed` 拼 `?expires=<unix>&sig=<HMAC-SHA256(path+expires, app.key)>`；`Validate` 校验签名与过期。签名 URL 的 HMAC 复用 [crypt.md](crypt.md)，**延后到 T16 交付**（T4 只实现 `To/ToAbsolute`，`Signed/Validate` 在 T16 补）。
- base URL：`app.url`（缺省用请求 Host 推导）。

## 5. 请求与响应（HTTP 层）

```go
// http/response.go
type Response struct {
    Code       int         `json:"code"`                  // 业务错误码（0=成功）
    Message    string      `json:"message"`
    Data       any         `json:"data,omitempty"`
    Pagination *Pagination `json:"pagination,omitempty"`  // 分页信封（列表接口）
    ReqID      string      `json:"request_id,omitempty"`
}

type Pagination struct {
    Total    int64 `json:"total"`
    Page     int   `json:"page"`
    PageSize int   `json:"page_size"`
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

- 请求 query：`page`（默认 1）、`page_size`（默认 20，上限 100，超限截断）。
- 响应：`{code:0, data:[...], pagination:{total,page,page_size}}`。
- `Context.Paginate(page, pageSize int, total int64)` 生成分页信封（`router/context_response.go`，T6）。

### 5.2 序列化约定

- JSON camelCase；时间 RFC3339；`omitempty` 省空值。
- 敏感字段（密码、token）`json:"-"` 或脱敏（对齐 [logger.md](logger.md)）。
- 业务模型 → DTO，不直接返回 gorm 模型。

### 5.3 请求输入与绑定

- 类型化 getter（§4.1 核心方法）+ 结构体绑定 `ShouldBind/ShouldBindQuery/ShouldBindUri` + `BindAndValidate`（[validate.md](validate.md)）。
- 文件上传：`c.File(name)` → `storage.Put`（storage 能力，T10）。
- 请求体上限 `server.max_body_bytes`，超限 413（`middleware` 实现，T27）。

## 6. CLI（cobra）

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
| `key:generate` | T8 | 生成 `app.key` 与 `jwt.secret` 两个独立密钥 |
| `new` | T9 | 脚手架骨架生成 |
| `make` | T9b | 文件生成（八类） |
| `seed` | T28 | 数据填充（factory/seeder） |

根命令 `axon` 由 T8 建（`cmd/root.go` + 上面四个内置子命令）；`new`/`make`/`seed` 分别由 T9/T9b/T28 注册。业务命令经 `CommandProvider.Register` 注入，享受同一套 app/logger/config。

## 7. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-3 | DI 风格 | 容器泛型 Resolve + Provider 手动装配（务实混合） |
| Q-5 | CLI 范围 | 内置 serve/migrate/routes:list/key:generate；new/make/seed 归脚手架/工厂 |
| Q-23 | 包分层 | 单向 DAG：support → 叶子 → router → middleware → bootstrap；Context 方法集中在 router 增量添加 |
| Q-29 | 路由增强 | 借鉴 Laravel Go：Resource 路由（7 CRUD）+ Fallback + MethodOverride + FromRoute 绑模型 |

## 8. 任务

- T1 组合根 + 容器 + Provider 接口（`Application` + 访问器 + `Container`）
- T4 Context + Router 封装（buildChain、链首 Context、Route 元数据、鉴权钩子、Routes()、URL）
- T6 统一响应 + 错误码 + 分页 + Recovery（含 `router/context_response.go`）
- T8 cobra 命令树 + bootstrap.Run + builtins.go + 优雅关闭 + 启动校验
- T30 多数据源（`Application.DB(name)/Database()` 访问器）
- T31 HTTP 客户端（`Application.HTTPClient()` 访问器）
- T34 路由增强（Resource/Fallback/MethodOverride/FromRoute）
- T36 Policy（`c.Can`，router/context_auth.go）
