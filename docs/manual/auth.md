# 鉴权与权限(auth)

> 状态:已确认|日期:2026-12-17
> 关联代码:`auth/`、`middleware/auth.go`、`router/route.go`、`router/context_auth.go`
> 契约:[auth.md](../architecture/auth.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[jwt]
default = "default"

[jwt.guards.default]
secret = "${JWT_SECRET}"   # HS 签名密钥,32+ 字节(来自 .env;旧模板兼容 AXON_JWT_GUARDS_DEFAULT_SECRET)
issuer = "demo"
# algo = "HS256"             # HS256 | HS384 | HS512(白名单,禁止 none)
# audience = "demo"
# ttl = "2h"                 # access token 有效期
# refresh_ttl = "720h"       # refresh token 有效期

# 多账号体系:每个 guard 独立 secret/issuer/audience/ttl
# [jwt.guards.admin]
# secret = "${AXON_JWT_GUARDS_ADMIN_SECRET}"
# issuer = "admin"
# ttl = "8h"
```

- 未配置 `[jwt.guards.*]` 时可用简写 `jwt.secret`(`AXON_JWT_SECRET`)作为 `jwt.default` 指向的 guard 密钥;`key:generate` 按 `config.toml` 中 `app.key` / 默认 guard secret 的活跃占位符输出同名变量（默认 `APP_KEY` / `JWT_SECRET`，旧模板或无法解析配置时回退 `AXON_*`）。新增 `[jwt.guards.<name>]` 需先在 TOML 声明**表和目标字段**，再用 `${VAR}` 占位符或 `AXON_JWT_GUARDS_<NAME>_*` 覆盖已声明字段（未在 TOML 出现的字段不会被自动映射发现）。
- Refresh token 存在共享 cache 中(按 `axon:refresh:<guard>:<user>:<family>` 命名空间);每个登录/设备链有独立 family,多实例需共享 cache。

## 2. 身份与 token 流程

`support.Identity` 是贯穿中间件/路由/策略的身份对象:

```go
type Identity struct {
    UserID   string
    TenantID string
    Roles    []string
    Guard    string // 签发/解析 token 的 guard 名,权限缓存按 guard 隔离
}
```

```go
// 签发(登录成功后;通常放在 LoginHandler 或命令行)
id := &support.Identity{UserID: "u1", TenantID: "t1", Roles: []string{"user"}}
access, refresh, err := app.JWT().Default().Sign(id)

// 校验(可手动调用)
parsed, err := app.JWT().Default().Parse(access)

// 轮换/撤销
// Refresh 消费旧 refresh 并在同一 family 内签发新的一对;旧 refresh 再次使用会触发重用检测并撤销整个 family。
newAccess, newRefresh, err := app.JWT().Default().Refresh(refresh)
_ = app.JWT().Default().Revoke(refresh)   // 撤销该 refresh 所在的单个登录/设备族
_ = app.JWT().Default().RevokeAll("u1")   // 撤销该用户在当前 guard 的全部 refresh family
// 注意:access token 到 exp 才失效;撤销窗口等于 jwt.ttl(建议 15m–2h,默认 2h)。

// 多 guard
adminMgr := app.JWT().Get("admin")
```

Token 通过 `Authorization: Bearer <access>` 发送;浏览器 WebSocket 可用 `Sec-WebSocket-Protocol: Bearer, <access>`。

## 3. 路由保护

```go
// 公开接口放在组外(或组级 Auth 之前)
r.GET("/api/ping", h.Ping)

// 组级鉴权:组内后续路由(及之后创建的子组)自动继承 AuthRequired 和 guard
protected := r.Group("/api").Auth()
protected.GET("/me", h.Me)
protected.GET("/posts", h.List).Perm("post:read")
protected.POST("/posts", h.Create).Perm("post:write")
protected.GET("/any", h.Any).Perm("post:read|post:write")

// 指定 guard:整个组统一使用 admin guard
admin := r.Group("/admin").Auth().Guard("admin")
admin.GET("/users", h.Users).Perm("admin:users")

// 组内单条路由覆盖:可选登录 / 切换 guard / 重新声明 Auth
admin.GET("/optional", h.Optional).AuthOptional()

// 可选登录:有 token 注入 Identity,无 token 仍然继续
r.GET("/feed", h.Feed).AuthOptional()

// 单条路由写法仍然可用
r.GET("/me", h.Me).Auth()
```

组级 `.Auth()/.AuthOptional()/.Guard(name)` 只影响调用之后通过该组注册的路由,以及之后创建的子组;路由级 `.Auth()/.AuthOptional()/.Guard()` 优先级更高。权限码 `.Perm(...)` 与 `.Name(...)` 仍按路由声明。

也可手动在中间件链使用:

```go
r.Use(middleware.AuthRequired(app.JWT(), "default"))
r.Use(middleware.Require(app.Authorizer(), []string{"post:read"}))
```

Handler 内:

```go
id := c.Identity() // *support.Identity;未登录为 nil
if id == nil { c.Fail(http.ErrUnauthorized); return }
```

## 4. RBAC 权限解析

默认 bootstrap 创建 `auth.NewRBACAuthorizer(c, nil, 0, 5*time.Minute)`——provider 为 nil 时所有权限码检查都拒绝。业务需注入自己的权限来源:

```go
// 方式一:Options.Authorizer 注入(此处用独立内存缓存示例;业务可传入自己的 cache 实例)
roleCache, _ := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: 5 * time.Minute}, nil)
opts.Authorizer = auth.NewRBACAuthorizer(roleCache, func(ctx context.Context, id *support.Identity) ([]string, error) {
    return loadUserPermissions(ctx, id.UserID) // 返回 ["post:read", ...];"*" 表示超级管理员
}, 0, 5*time.Minute)

// 方式二:Provider 内覆盖
func authProvider(app *axon.Application) error {
    app.SetAuthorizer(auth.NewRBACAuthorizer(app.Cache(), provider, 0, 5*time.Minute))
    return nil
}
```

- 权限结果按 `(tenant, version, user, guard)` 缓存;`InvalidateUser(tenantID, userID)` 按用户失效全部 guard 缓存;`BumpVersion()` 或 `InvalidateAll()` 提供全量失效(`InvalidateAll` 递增 version 并删除权限前缀,缓存删除错误会返回)。`Version()` 可读取当前版本。
- 权限检查默认单次 provider 调用超时 2s,可用 `authz.SetProviderTimeout(d)`(非正值恢复默认)调整,并尊重请求 context 的取消/更短 deadline。`Check(id, perms)` 为兼容入口;需要错误语义时使用 `CheckContext(ctx, id, perms) (bool, error)`。
- provider 调用受内部并发上限(32)保护:provider 忽略 ctx 阻塞时不会持续累积 goroutine,最多占用上限个槽位,后续检查在超时内等待并在超时后返回 503 不可用;provider 返回/panic 后释放槽位恢复。**provider 必须尊重 `ctx.Done()` 并尽快返回**,不要在 provider 内无限阻塞。
- `.Perm(...)` 中间件区分:权限不足返回 **403**;provider 超时/取消/错误/panic 返回 **503**(`permission check unavailable`,不泄漏底层错误)且不进入 handler;旧自定义 `Authorizer`(仅实现 `Check`)仍可用。
- 规则:all-of;单个权限码内 `a|b` 为 any-of;`*` 超级管理员短路。

## 5. 资源级 Policy

Policy 叠加在 RBAC 之上:先按资源 Go 类型名 canonical 化(小写并去掉下划线/连字符/空格,如 `UserProfile`/`user_profile` → `userprofile`)查找已注册 Policy,命中则用 Policy 决策(即使返回 false 也不回退 RBAC),否则回退 RBAC。生成项目由 `AppServiceProvider` 显式 `policies.Bind(app)` 装配 `internal/policies` 收集的 policy。

```go
// internal/policies/post.go(或 axon make policy Post 生成)
type PostPolicy struct{}

func (p *PostPolicy) Authorize(id *support.Identity, action string, resource any) bool {
    post, ok := resource.(*models.Post)
    if !ok || id == nil || post == nil { return false }
    if hasRole(id, "admin") { return true } // 管理员短路
    switch action {
    case "update", "delete":
        return post.AuthorID == id.UserID
    default:
        return false
    }
}

// 生成文件使用包内收集（由 AppServiceProvider 调用 policies.Bind(app) 装配）：
// var _ = register("post", &PostPolicy{})
```

Handler 内:`c.Can("update", post)`(provider 不可用时 fail-closed 返回 false),需要观察错误时用 `c.CanContext(ctx, "update", post) (bool, error)`;直接调用请使用 `app.PolicyRegistry().Can(...)` / `CanContext(...)`(直接 `auth.Can`/`auth.CanContext` 只查全局兼容 registry,不会看到 app-scoped policy)。`internal/policies` 由 `AppServiceProvider.Register` 显式 `policies.Bind(app)` 装配到 Application-scoped registry,新增 policy 文件无需改接线。

## 6. 示例与验证

生成项目已带:
- `GET /api/me`(`app/routes/api.go` + `internal/handlers/auth.go`):`.Auth()` 保护,返回 `c.Identity()` JSON;无 token 401。
- `app/console/token.go`:`token:issue <user-id> [--tenant t1] [--roles admin,user]` 为 default guard 签发 access/refresh token;production 默认拒绝(需 `--force`)。
- `examples/auth.go`(`IssueToken`、`CanUpdate`)、`internal/policies`(`axon make policy Post` 生成并由 `policies.Bind(app)` 装配)。

本地验证(先在另一终端启动 `go run . serve`,且 Redis 可达):
```bash
TOKEN=$(go run . token:issue u1 --roles admin 2>/dev/null | sed -n 's/^access_token=//p')
curl -i http://127.0.0.1:8080/api/me                         # 401
curl -i -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/api/me  # 200,返回 Identity
```

## 7. 注意

- `JWTManager.Get`/`GuardRegistry.Get` 对未知 guard 会 panic;bootstrap 已校验配置,运行期 guard 名必须与配置一致。
- `custom guard` 的权限缓存与 Identity.Guard 绑定,不同账号体系相同 UserID 不会串权限。
- 修改密钥会使旧 access token 失效;轮换密钥时旧 refresh token 也需重新登录。
- refresh token 是一族一轮换的 single-use token;重放已消费的旧 refresh 会撤销该族全部 refresh(含最新一代),请确保客户端串行刷新并持久化最新 token。为兼容升级前 familyless refresh token,旧格式 token 仍可消费一次并升级为带 family 的 token;旧格式 token 被重放时会保守撤销当前 guard/user 的全部 refresh family,cache 故障时不会触发撤销。
- refresh 并发锁使用统一的 `lease` + `Heartbeat`（默认 10s TTL，失权取消当前临界区 context）；锁 key 位于 `axon:refresh:` 命名空间，`cache.Clear` 会保留在途锁。
- `Revoke`/`RevokeAll` 只撤销 refresh family;已签发 access token 仍在 `exp` 前有效,生产环境请将 `ttl` 设为可接受的短窗口。
