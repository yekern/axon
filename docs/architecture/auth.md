# 鉴权与权限（auth）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`auth/`（jwt.go、authorizer.go）、`support/identity.go`、`middleware/auth.go`
> 契约：[framework-overview.md](framework-overview.md) §6（`JWTConfig`）
> 取代：无｜被取代：无

## 1. 需求

JWT 签发/校验 + refresh token + 权限（RBAC），支撑 [core-architecture.md](core-architecture.md) §4 的 `Route.Auth/Permissions` 自动鉴权。

## 2. 身份 Identity（support 包）

`Identity` 是 auth 与 router 共用的值类型，放 [core-architecture.md](core-architecture.md) §0 的 `support/` 包（零依赖），避免 auth↔router 成环：

```go
// support/identity.go
type Identity struct {
    UserID   string
    TenantID string   // 多租户（无租户为空）
    Roles    []string // 可选：角色（权限码不内嵌 JWT，仅身份）
    Guard    string   // 认证该身份的 JWT guard（权限缓存按 guard 隔离）
}
```

context key 常量（`support.IdentityKey`、`support.SessionKey`、`support.CookieKey`、`support.NoCSRFKey`、`support.AuthorizerKey`、`support.ViewKey`、`support.ConfigKey` 等）也放 `support/`；`support.ContextKey` 是 `string` 别名且常量统一带 `axon:` 前缀，callsite 直接传常量即可。

## 3. JWTManager（签发 / 解析 / 校验）

```go
// auth/jwt.go
type JWTManager struct {
    key      []byte        // HS 密钥（HMAC-SHA）
    algo     string        // HS256|HS384|HS512（白名单）
    issuer   string
    audience string
    ttl      time.Duration
}

func (m *JWTManager) Sign(identity *Identity) (access, refresh string, err error)
func (m *JWTManager) Parse(token string) (*Identity, error)  // 校验签名/exp/iss/aud/typ
func (m *JWTManager) Refresh(refreshToken string) (access, newRefresh string, err error) // 消费旧 refresh 并同族轮换
func (m *JWTManager) Revoke(refreshToken string) error        // 撤销一个登录族(单设备登出)
func (m *JWTManager) RevokeAll(userID string) error           // 撤销该用户当前 guard 的全部登录族
```

- **身份放 JWT**（用户 ID、租户、可选角色）；权限码不在 JWT 里，请求时经 Authorizer 解析（§5）。
- **算法白名单**：`algo` 只允许 HS256/HS384/HS512；禁止 `none`，解析时固定用配置算法、不信任 header 的 `alg`（防 HS/RS 混淆）。
- **校验**：签名 → `exp` → `iss`/`aud` → token 类型（access/refresh 分离）；租户/账号状态（封号、禁用）不由 `Parse` 查询，业务需在鉴权后/Authorizer 中校验。任一失败返回 401。
- **密钥来源**：多 guard 配置在 `[jwt.guards.<name>] secret`（HS，32+ 字节）；`key:generate` 按 `config.toml` 活跃占位符输出同名变量（默认 `APP_KEY`（[crypt.md](crypt.md)）/ `JWT_SECRET`，旧模板或无法解析配置时回退 `AXON_APP_KEY` / `AXON_JWT_GUARDS_DEFAULT_SECRET`）两个独立密钥，不混用。未配置 `guards` 时顶层 `jwt.secret`（`AXON_JWT_SECRET`）作为 `jwt.default` 指向 guard 的兼容简写；新增 `[jwt.guards.<name>]` 需先在 TOML 声明**表和目标字段**，再以 `${VAR}` 或 `AXON_JWT_GUARDS_<NAME>_*` 覆盖已声明字段。首版仅 HS256/HS384/HS512，不支持 RS。

## 4. refresh token 与撤销 / 登出

- access token 短 TTL（`jwt.ttl`，默认 2h；生产建议按业务缩短到 15m–2h）；refresh token 长 TTL（`jwt.refresh_ttl`，如 30 天），存共享 cache（key `axon:refresh:<guard>:<encoded-user>:<encoded-family>:<jti>`，TTL=refresh_ttl）。refresh token 的 JWT claim 携带 `fam` 家族 ID。
- **刷新与重用检测**：`Sign` 每次登录创建新 refresh token family；`Refresh` 校验签名/家族并原子消费旧 refresh，在同一 family 内签发新 access + 新 refresh（轮换）。旧 refresh 再次出现（已消费/已撤销/缓存不存在）时视为重用，立即按 family 前缀撤销该族全部 refresh 并返回错误，攻击者与合法用户都需要重新登录；不同 family、不同用户、不同 guard 互不影响。
- **legacy familyless refresh token 兼容**：升级前签发、`fam` 为空的 refresh token 仍可通过旧 key（`axon:refresh:<guard>:<encoded-user>:<jti>`）消费一次并升级为带 family 的 successor；旧 key 真实 miss（已消费/已撤销/重放）时无法定位单族，按安全策略撤销当前 guard/user 的全部 refresh family 并返回 reuse 错误；cache 后端故障不触发撤销，保持 T70 fail-closed。
- **登出**：`Revoke(refreshToken)` 撤销该 token 所在的单个登录/设备族；`RevokeAll(userID)` 删除该用户在当前 guard 的全部 family。改密/封号场景需对需要下线的 guard 逐一 `RevokeAll`；`InvalidateUser` 按用户前缀失效全部 guard 的权限缓存并返回错误。
- **access token 撤销窗口**：access token 是无状态 JWT，不维护服务端黑名单；`Revoke`/`RevokeAll`/改密后已签发的 access 仍有效直到 `exp`，因此撤销窗口等于 `jwt.ttl`。生产应将 access TTL 设为可接受的短窗口（建议 15m–2h，默认 2h），需要即时下线时依赖短 TTL 到期。

## 5. Authorizer / RBAC（权限）

权限码在请求时经 `Authorizer` 解析，结果缓存在框架 `cache` 后端。理由：权限内嵌 JWT 会导致 token 膨胀、无法即时吊销、改权限要重签；缓存查询则两者兼得。

```go
// auth/authorizer.go
type Authorizer interface {
    Check(id *support.Identity, required []string) bool   // 兼容接口：required 全满足（all-of）；id 为 nil 返回 false
}
type ContextAuthorizer interface {
    Authorizer
    CheckContext(ctx context.Context, id *support.Identity, required []string) (bool, error)
}
var ErrAuthorizerUnavailable = errors.New("auth: permission check unavailable")
```

- **多权限码语义固定为 all-of**：`Route.Permissions` 多个码须全部满足；单码内部的 `any-of` 用 `|` 分隔（如 `user:read|user:write`）。
- 内置 `RBACAuthorizer`：角色 → 权限码，查 DB（或缓存），支持超级管理员短路。`CheckContext` 为上下文感知入口，`Check` 保留为兼容包装（内部调用 `CheckContext(context.Background(), ...)`）；`auth.CheckContext`/`auth.CanContext` 会优先使用 `ContextAuthorizer`，旧自定义 `Authorizer` 自动回退 `Check`。
- **可用性错误语义**：provider 返回 error、超时、调用方取消或 panic 时 `CheckContext` 返回 `(false, ErrAuthorizerUnavailable)`（panic 被恢复且 fail-closed）；权限不足仍是 `(false, nil)`。缓存读取错误按 T70 策略回退 provider，provider 结果仍权威。
- **provider 超时与并发边界(T137)**：默认单次 provider 调用 2s，可通过 `(*RBACAuthorizer).SetProviderTimeout(d)` 配置（非正值恢复默认）；同时尊重调用方 ctx 的更短 deadline/取消。每个 `RBACAuthorizer` 内置有界 provider 并发槽位（内部上限 32），provider goroutine 总数不会随超时调用无限累积：provider 忽略 ctx 阻塞时最多占用上限个槽位，后续调用在调用方/provider 超时内等待槽位，超时后 fail-closed 返回 `ErrAuthorizerUnavailable`；provider 返回或 panic 后释放槽位并可恢复。**provider 契约：必须尊重 `ctx.Done()` 并尽快返回**；若 provider 永久阻塞耗尽槽位，权限检查会持续返回不可用直到在途调用返回。
- **多租户范围**：`Authorizer.Check`/`CheckContext` 以 `id.TenantID` 为范围，角色/权限码查询限定租户；权限缓存 key 含 `(tenant, version, user, guard)`，不同 guard 的同名用户互不串权限。权限码表由各项目自维护（DB 种子数据，框架不内置业务权限码）。
- **缓存失效**：角色/权限变更时递增版本或按用户删 key；TTL 可配。`InvalidateUser` 按用户前缀删除全部 guard 缓存并返回删除错误；`BumpVersion()`/`InvalidateAll()` 提供全量失效（后者递增 version 并删除 `perm:` 前缀，删除错误上抛）。
- **refresh 并发**：`Sign`、`Refresh`（消费旧 token + 同族签发）与 `RevokeAll`（`Revoke` 同样加锁）按用户串行化；内置 `AtomicLockStore` 使用统一 `lease.Lease` + `Heartbeat`（锁 key `axon:refresh:lock:<guard>:<encoded-user>`，位于 `cache.KeyPrefixRefresh` 保留命名空间，`cache.Clear` 不会删除在途锁），acquire/renew/release 均有界，失权会取消当前临界区 context 并返回失权错误；缺失 `AtomicLockStore` 时回退进程内互斥锁。避免强制下线/登出与刷新竞争留下有效 refresh token 或产生跨实例复用窗口。
- **单请求去重**：`Check` 结果经 `Context.HasScope/AddScope`（[core-architecture.md](core-architecture.md) §4.1）缓存，同一请求重复校验直接命中（由 `middleware.Require` 维护）。

## 6. 鉴权 / 权限中间件

由 Router 按 `Route.Auth/Permissions` 自动插入（[core-architecture.md](core-architecture.md) §4.3）；实现经 `Router.SetAuthFactories` 由 bootstrap 注入 `middleware.AuthRequired/Require`。**构造函数注入依赖，不访问 `c.app`**：

```go
// middleware/auth.go (简化签名)
func AuthRequired(guards *auth.GuardRegistry, guard string, onFailure ...func(*router.Context) bool) router.MiddlewareFunc
func AuthOptional(guards *auth.GuardRegistry, guard string) router.MiddlewareFunc
func Require(authz auth.Authorizer, perms []string) router.MiddlewareFunc
```

- `AuthRequired` 用 `guards.Get(guard)` 解析 token；失败调用可选 `onFailure`(返回 false 时仍强制 `c.Abort()` 停止后续 handler)；成功 `c.Set(support.IdentityKey, id)` 并 `c.Next()`。
- `Require` 逐个权限码查询 `Context.HasScope(perm)`，校验通过后对**每个** perm 调用 `AddScope`，使后续更小子集权限检查直接命中请求级缓存。`c.Set(support.IdentityKey, id)`/`c.Get` 直接使用常量（`support.ContextKey` 为 string 别名）。
- `Require` 调用 `auth.CheckContext(c.Request.Context(), authz, id, perms)`：权限不足返回 403 `ErrForbidden`；provider/cache 超时、取消或错误返回 503 信封(`permission check unavailable`，底层错误仅记日志不泄漏)，并 abort；两者都不会进入 handler。旧的只实现 `Check` 的自定义 Authorizer 继续按 403/allow 工作。

## 7. 授权策略 Policy（资源级授权）

RBAC 权限码回答「有没有 `post:update` 权限」，但**资源级授权**（「能不能更新**这条**帖子」——作者本人/归属/状态）每项目都要手写。Policy 把资源级规则集中成策略对象，叠加在 Authorizer 之上（借鉴 Laravel Go 的 `auth/policy.go`）：

```go
// auth/policy.go
type Policy interface {
    Authorize(id *support.Identity, action string, resource any) bool
}

func RegisterPolicy(resource string, p Policy)          // canonical key:"UserProfile"/"user_profile"→"userprofile"
func Can(id *support.Identity, authorizer Authorizer, action string, resource any) bool
func CanContext(ctx context.Context, id *support.Identity, authorizer Authorizer, action string, resource any) (bool, error)
```

- **判定流程**（`Can`）：`id := c.Identity()`，nil → false；有 `Policy(resource 类型)` → `policy.Authorize(id, action, resource)`；无 Policy → 回退 `Authorizer.Check(id, []string{action})`。Policy 一旦命中即完全接管(返回 false 也**不会**静默回退 RBAC)。
- **规范化键**：`RegisterPolicy(resource)` 与 `policyFor(resource)` 共用同一 canonical 规则——转小写并去除下划线/连字符/空格等非字母数字字符(`UserProfile`、`user_profile`、`user-profile` → `userprofile`)；生成项目通过 `AppServiceProvider` 调用 `policies.Bind(app)` 将包内收集的 policy（`make policy UserProfile` 生成 `register("userprofile", &UserProfilePolicy{})`）显式写入 Application-scoped registry，可经 `app.PolicyRegistry().Can(id, app.Authorizer(), "update", &models.UserProfile{})` 命中（直接调用 `auth.Can` 只查全局兼容 registry，不会看到 app-scoped policy）。相同 canonical 键重复注册替换旧策略，传 nil 移除；生成器仍拒绝覆盖已存在文件。
- **Context 接入**：`c.Can(action, resource)` 与 `c.CanContext(ctx, action, resource)`（`router/context_auth.go`，从 KV 取 `support.Identity` + `authorizer`；bootstrap 将 app.PolicyRegistry 绑定到 Router，Context 优先委托 `app.PolicyRegistry().CanContext`，否则回退 `auth.CanContext`，默认使用请求 ctx）——`auth` 不 import `router`，`router` 单向 import `auth`。`Can` 在 provider 不可用时 fail-closed 返回 false；需要区分错误用 `CanContext`。
- **示例**：`PostPolicy.Authorize` = 管理员短路 || 作者本人；业务 handler 里 `if !c.Can("update", post) { c.Fail(http.ErrForbidden) }`。
- **定位**：Policy 是**叠加层**，不替代 RBAC——权限码管「类」，Policy 管「实例」。

## 8. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-2 | 权限来源 | 可插拔 Authorizer：JWT 只放身份，权限码请求时查缓存/DB |
| Q-31 | 授权策略 | Policy 资源级授权（叠加 RBAC）：`Can(action, resource)` 先 Policy 后权限码 |

## 9. 任务

- T5 鉴权（JWT）+ 权限中间件：JWTManager 签发/解析/校验（算法白名单、issuer/audience）；refresh 签发/刷新/撤销/登出；Authorizer/RBAC（all-of + 缓存失效）；Auth/Require 自动插入。
- T36 Policy：`Policy` 接口 + `RegisterPolicy` + `Can`/`c.Can`（先 Policy 后 RBAC）。
- T77 Authorizer CheckContext：上下文感知检查、provider 超时/panic fail-closed、middleware 403/503 映射、`InvalidateAll`/`BumpVersion` 与 `CanContext`。
