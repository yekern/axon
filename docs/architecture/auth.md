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

context key 常量（`support.IdentityKey`、`support.SessionKey`、`support.ScopesKey`、`support.I18nKey`、`support.ValidateKey` 等）也放 `support/`。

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
func (m *JWTManager) Refresh(refreshToken string) (access, newRefresh string, err error) // 消费旧 refresh 并轮换
func (m *JWTManager) Revoke(refreshToken string) error        // 登出/撤销
func (m *JWTManager) RevokeAll(userID string) error           // 强制下线
```

- **身份放 JWT**（用户 ID、租户、可选角色）；权限码不在 JWT 里，请求时经 Authorizer 解析（§5）。
- **算法白名单**：`algo` 只允许 HS256/HS384/HS512；禁止 `none`，解析时固定用配置算法、不信任 header 的 `alg`（防 HS/RS 混淆）。
- **校验**：签名 → `exp` → `iss`/`aud` → token 类型（access/refresh 分离）；租户/账号状态（封号、禁用）不由 `Parse` 查询，业务需在鉴权后/Authorizer 中校验。任一失败返回 401。
- **密钥来源**：多 guard 配置在 `[jwt.guards.<name>] secret`（HS，32+ 字节）；`key:generate` 生成 `.env` 兼容的 `AXON_APP_KEY`（[crypt.md](crypt.md)）与 `AXON_JWT_GUARDS_DEFAULT_SECRET` 两个独立密钥，不混用；未配置 `guards` 时顶层 `jwt.secret`（`AXON_JWT_SECRET`）作为 `jwt.default` 指向 guard 的兼容简写。首版仅 HS256/HS384/HS512，不支持 RS。

## 4. refresh token 与撤销 / 登出

- access token 短 TTL（`jwt.ttl`，如 2h）；refresh token 长 TTL（`jwt.refresh_ttl`，如 30 天），存共享 cache（key `axon:refresh:<guard>:<encoded-user>:<jti>`，TTL=refresh_ttl）。
- **刷新**：`Refresh` 校验签名且缓存中存在 → 原子消费旧 refresh 并签发新 access + 新 refresh（轮换，旧 refresh 失效）；`Refresh` 与 `RevokeAll` 按用户串行化。
- **登出**：`Revoke` 从缓存删对应 refresh；access 到 `exp` 自然失效（不维护服务端黑名单）。
- **强制下线**：`RevokeAll(userID)` 删该用户全部 guard 的 refresh——改密/封号场景；`InvalidateUser` 失效权限缓存并返回错误。

## 5. Authorizer / RBAC（权限）

权限码在请求时经 `Authorizer` 解析，结果缓存在框架 `cache` 后端。理由：权限内嵌 JWT 会导致 token 膨胀、无法即时吊销、改权限要重签；缓存查询则两者兼得。

```go
// auth/authorizer.go
type Authorizer interface {
    Check(id *support.Identity, required []string) bool   // 语义：required 全满足（all-of）；id 为 nil 返回 false
}
```

- **多权限码语义固定为 all-of**：`Route.Permissions` 多个码须全部满足；单码内部的 `any-of` 用 `|` 分隔（如 `user:read|user:write`）。
- 内置 `RBACAuthorizer`：角色 → 权限码，查 DB（或缓存），支持超级管理员短路。
- **多租户范围**：`Authorizer.Check` 以 `id.TenantID` 为范围，角色/权限码查询限定租户；权限缓存 key 含 `(tenant, version, user, guard)`，不同 guard 的同名用户互不串权限。权限码表由各项目自维护（DB 种子数据，框架不内置业务权限码）。
- **缓存失效**：角色/权限变更时递增版本或按用户删 key；TTL 可配。`InvalidateUser` 按用户前缀删除全部 guard 缓存并返回删除错误。
- **refresh 并发**：`Refresh` 的消费旧 token + 签发新 token 与 `RevokeAll` 按用户串行化（`AtomicLockStore` 跨实例锁，缺失时进程内锁），避免强制下线与刷新竞争留下有效 refresh token。
- **单请求去重**：`Check` 结果经 `Context.HasScope/AddScope`（[core-architecture.md](core-architecture.md) §4.1）缓存，同一请求重复校验直接命中（由 `middleware.Require` 维护）。

## 6. 鉴权 / 权限中间件

由 Router 按 `Route.Auth/Permissions` 自动插入（[core-architecture.md](core-architecture.md) §4.3）；实现经 `Router.SetAuthFactories` 由 bootstrap 注入 `middleware.AuthRequired/Require`。**构造函数注入依赖，不访问 `c.app`**：

```go
// middleware/auth.go
func AuthRequired(jwt *auth.JWTManager) router.HandlerFunc {
    return func(c *router.Context) {
        token := bearer(c.Request)
        id, err := jwt.Parse(token)
        if err != nil { c.Fail(http.ErrUnauthorized); return }
        c.Set(support.IdentityKey, id)   // 写入 KV，c.Identity() 读取
        c.Next()
    }
}
func Require(authz auth.Authorizer, perms []string) router.HandlerFunc {
    return func(c *router.Context) {
        if c.HasScope(strings.Join(perms, ",")) { c.Next(); return }
        id := c.Identity()
        if id == nil || !authz.Check(id, perms) {
            c.Fail(http.ErrForbidden); return
        }
        c.AddScope(strings.Join(perms, ","))
        c.Next()
    }
}
```

## 7. 授权策略 Policy（资源级授权）

RBAC 权限码回答「有没有 `post:update` 权限」，但**资源级授权**（「能不能更新**这条**帖子」——作者本人/归属/状态）每项目都要手写。Policy 把资源级规则集中成策略对象，叠加在 Authorizer 之上（借鉴 Laravel Go 的 `auth/policy.go`）：

```go
// auth/policy.go
type Policy interface {
    Authorize(id *support.Identity, action string, resource any) bool
}

func RegisterPolicy(resource string, p Policy)          // "post" → PostPolicy{}
func Can(id *support.Identity, authorizer Authorizer, action string, resource any) bool  // 不 import router
```

- **判定流程**（`Can`）：`id := c.Identity()`，nil → false；有 `Policy(resource 类型)` → `policy.Authorize(id, action, resource)`；无 Policy → 回退 `Authorizer.Check(id, []string{action})`。
- **Context 接入**：`c.Can(action, resource)`（`router/context_auth.go`，从 KV 取 `support.Identity` + `authorizer`，调 `auth.Can(id, authorizer, ...)`）——`auth` 不 import `router`，`router` 单向 import `auth`。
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
