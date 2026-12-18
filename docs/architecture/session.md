# 会话（session）+ CSRF

> 状态：已确认｜日期：2026-12-16
> 关联代码：`session/`、`csrf/`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 会话（session）

自研轻量**服务端** session——cookie 只放不透明 ID（`crypt.Random` 生成，见 [crypt.md](crypt.md)），数据存框架 `cache` 层。评估过 `gin-contrib/sessions`：其 cookie store 把数据序列化进 cookie（4KB 上限、需额外加密），redis store 又耦合 go-redis；自研能与验证码/缓存同栈（缓存后端在 memory/redis/ristretto/database 间切换）。

```go
// session/session.go
type Session struct {
    store  cache.CacheInterface
    id     string
    values map[string]any
    dirty  bool
}
func (s *Session) ID() string
func (s *Session) Get(key string) (any, bool)
func (s *Session) Set(key string, v any)
func (s *Session) Delete(key string)
func (s *Session) Touch()         // 标记 dirty(仅刷新 TTL/cookie,不改变值)
func (s *Session) Save() error    // 仅 dirty 时序列化写回 store，并刷新 TTL
func (s *Session) Destroy() error // 删 store + 清 cookie
func (s *Session) Regenerate() error // 换新 ID（保留数据），登录/提权后调用防固定攻击

// session/manager.go（叶子包：import gin，不 import router）
type Manager struct {
    store cache.CacheInterface
    opts  config.SessionConfig
}
func New(cache cache.CacheInterface, cfg config.SessionConfig) *Manager
func (m *Manager) From(gc *gin.Context) *Session        // 读 cookie → store → Session
func (m *Manager) Save(gc *gin.Context, s *Session) error
```

- **Context 接入**：`c.Session() *Session` 是 `router/context_session.go`（T25）方法，读 KV 的 `session.Manager` 再 `From(c.Context)`；会话中间件 `middleware.Session(mgr)` 只在请求内懒加载内存 session：无 cookie 时 `From` 返回临时 Session 对象但不写 cookie/缓存，只有 `Set/Delete/Touch`（或 CSRF token 生成）标记 dirty 后才持久化并在成功后写 `Set-Cookie`。未修改的 API/404 请求不产生 `Set-Cookie`、不写 session 存储。
- **存储不可用 fail-closed**：session 读取使用 cache 错误感知路径（`cache.Fetch`/ErrorAware 契约）。`Manager.FromWithError`/`From`、`Session.Save`/`Regenerate` 与 `Manager.SyncCookie` 能区分真 miss 与后端错误：已有 session cookie 遇到存储故障时不伪造新匿名 session、不丢弃 pending delta、不误标 invalid；中间件在初始读取失败时直接返回 503 且不进入业务 handler、不写 session cookie。响应写出前的 hook 先持久化成功才写 `Set-Cookie`；持久化/锁/校验失败时以 503 替换 handler 响应且不发送未持久化 cookie（`Manager.Save`/`SyncCookie` 返回错误，不再静默）。`Session.Save` 的后端读错误会保留 dirty/pending 状态供重试。
- **Context 与超时传播（T126/T143）**：`load`/`storeValues`/`delete` 与本地/分布式锁 acquire/release 均从请求 `c.Request.Context()`（或调用方 context）派生有界 context；单个缓存操作默认 5s、锁操作沿用 `sessionLockOpTimeout`，调用方更短 deadline 优先。请求取消时停止等待并返回错误，失败仍保留 pending delta、不提前写 cookie，中间件保持 503 fail-closed。分布式锁 heartbeat 的 `OnLost` 会取消临界区 context；`Save`/`Destroy`/`Regenerate` 使用该 context 执行 load/store/delete，并在清空 pending/dirty、切换 ID、写 cookie 前检查 lease 失权；失权时返回 `session: distributed lock lost` 并保留 pending/dirty，不发出成功或清除 cookie。遵守 context 的内置 cache 后端不会在失权后继续等待/提交；忽略 context 的自定义 store 需自行保证失权后不提交写入。
- **后端跟随框架 cache**：`[cache] driver=redis` 则 session 存 redis（多实例共享），`memory` 则单机，无独立驱动配置。
- **防固定攻击**：登录/提权成功后调用 `Session.Regenerate()` 换新 ID（数据保留）；`SameSite=None` 必须配 `Secure=true`（启动期校验）。
- **安全**：`HttpOnly` 默认开、`SameSite=lax`；`app.env=production` 启动校验强制 `session.secure=true` 与 `cookie.secure=true`（HTTPS），否则拒绝启动；ID 用 `crypto/rand`，序列化用框架 JSON 编码。
- **TTL 滑动续期**：仅 dirty 的 `Save` 刷新过期时间；需要无修改续期时显式调用 `Session.Touch()`。
- **并发保存语义**：单请求内多次 `Set` 合并后一次 `Save`；同一 session 的并发写用 per-session 锁串行化，后写合并（非整体覆盖），避免字段丢失；多实例共享 `redis`/`database` cache 时经 `cache.AtomicLockStore`（`SetNX` + owner 校验释放）跨进程串行化。

- **统一 Lease（T79/T143）**：跨实例 session 锁复用 `lease.Lease` + `lease.Heartbeat`（owner token、有界续租/释放、TTL 级失权）；`HeartbeatHooks.OnLost` 取消临界区 context 并把失权传递到正在进行的 cache 操作，失权时解锁返回 `session: distributed lock lost` 且不执行用户态状态切换（保留 pending/dirty、不写/不清 cookie）；局部锁语义与等待上限保持不变。
## 2. CSRF

同步令牌（synchronizer token）模式，token 存 session，恒定时间比较：

```go
// csrf/csrf.go（叶子包，纯 token 生成/校验）
type CSRF struct{}
func (c *CSRF) Token() string                          // crypt.RandomHex(32) 生成 64 位十六进制
func (c *CSRF) Verify(stored, provided string) bool    // subtle.ConstantTimeCompare
```

- **作用域与 JWT API 豁免**：CSRF 依赖浏览器自动携带 cookie；Bearer JWT 在 `Authorization` 头、浏览器不自动带，故**无状态 JWT API 天然免疫 CSRF**。中间件按「请求带 `Authorization` 头（Bearer）→ 跳过」判定（早于鉴权即可判断，无需等鉴权结果）；`Route.NoCSRF=true` 显式豁免（服务端回调等，见 [core-architecture.md](core-architecture.md) §4.3）。默认对「有 session 的写请求」全局校验。
- **流程**：安全方法（GET/HEAD/OPTIONS/TRACE）不强制创建 session/token；服务端模板渲染 `{{csrf}}` 时按需生成 token 并绑定 session ID（标记 dirty 后随响应保存）。`POST/PUT/PATCH/DELETE` 从 `X-CSRF-Token` 头或 `_csrf` 表单字段取回，与 session 值 `subtle.ConstantTimeCompare` 比对,不符返回 403;无 session/token 或绑定/session ID 不符直接 403,不创建 session。
- **Token 生命周期**：`Token()` 首次访问生成并写入 session（同时把 session ID 绑定在 `_csrf_sid`）；登录/提权后随 `Session.Regenerate()` 一并轮换；同一请求内 `Regenerate()` 后立刻 `c.Render` 时，模板 `{{csrf}}` 会检测绑定不匹配并生成/写回新 token，保证渲染出的表单首个 POST 可用。
- **加固（可选）**：`Origin`/`Referer` 校验为第二道防线；`SameSite=lax` 已阻断大多数跨站，`SameSite=None` 必须 `Secure=true`。
- **安全方法豁免**：`safe_methods`（GET/HEAD/OPTIONS/TRACE）跳过校验；app.env=production 启动校验强制 `csrf.enabled=true` 且拒绝 `safe_methods` 包含非 GET/HEAD/OPTIONS/TRACE 的方法。
- **双通道**：SPA 走 header，服务端渲染表单走隐藏字段，同一套中间件。

## 3. 配置

```go
type SessionConfig struct {
    CookieName string `mapstructure:"cookie_name"` // axon_session
    TTL        int    `mapstructure:"ttl"`         // 秒
    HttpOnly   bool   `mapstructure:"http_only"`
    Secure     bool   `mapstructure:"secure"`   // 生产 HTTPS 设 true
    SameSite   string `mapstructure:"same_site"` // lax|strict|none
    Domain     string `mapstructure:"domain"`
    Path       string `mapstructure:"path"` // /
}

type CsrfConfig struct {
    Enabled     bool     `mapstructure:"enabled"`
    HeaderName  string   `mapstructure:"header_name"`  // X-CSRF-Token
    FieldName   string   `mapstructure:"field_name"`   // _csrf
    SafeMethods []string `mapstructure:"safe_methods"` // GET/HEAD/OPTIONS/TRACE
}
```

```toml
[session]
cookie_name = "axon_session"
ttl = 7200
http_only = true
secure = false        # 生产 HTTPS 设 true
same_site = "lax"
domain = ""
path = "/"

[csrf]
enabled = true
header_name = "X-CSRF-Token"
field_name = "_csrf"
safe_methods = ["GET", "HEAD", "OPTIONS", "TRACE"]
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-19 | 会话 | 自研服务端 Session（cookie 只放不透明 ID，数据存框架 cache，后端跟随 `[cache]`） |
| Q-20 | CSRF | 自研同步令牌中间件，token 存 session，恒定时间比较，支持 header/表单字段 |

## 5. 任务

- T25 会话：Session + Manager + 中间件 + cache 后端，验收 `go test ./session -run 'TestSetGet|TestDestroy|TestTTL'`
- T70 安全路径 fail-closed：错误感知 cache 读取、session 503/不提前发 cookie、JWT refresh 故障不撤销 family
- T26 CSRF：中间件 + Token + 恒定时间比较，验收 `go test ./csrf -run 'TestPass|TestReject|TestSafeMethods'`
