# 全局中间件（middleware）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`middleware/{cors.go,ratelimit.go,recovery.go,accesslog.go}`
> 契约：[framework-overview.md](framework-overview.md) §6（`CorsConfig`/`RateLimitConfig`）
> 取代：无｜被取代：无

## 1. 固定装配顺序

框架中间件由 **bootstrap（组合根）** 按固定顺序 `r.Use(...)` 装配（`Router` 只提供 `Use/Group`，不 import middleware；见 [core-architecture.md](core-architecture.md) §0/§4.3）。顺序如下，业务中间件插在「用户全局」之后：

0. `MethodOverride`(预路由:在 gin 路由匹配与全部全局中间件之前改写 `_method`;先查 query,需要时在 `server.max_body_bytes`/1MiB 边界内检查表单 body 并恢复 `req.Body`/`GetBody`;multipart 仅内存扫描 `_method`,不预调用 `ParseMultipartForm`/不落盘)
   - **已知超限请求的提前拒绝**：`Content-Length > max_body_bytes` 时，路由链在挂载 Context / 标记 NoCSRF 后、业务全局中间件与前 10 项框架全局中间件之前直接返回 413（Raw 路由除外，但其 `Request.Body` 已包 `MaxBytesReader`）。这是有意的防放大取舍：该 413 不包含 CORS / Request-ID / AccessLog 处理；未知长度请求进入全局 `body_limit`，同链 CORS/RequestID/AccessLog 正常生效。
1. `AccessLog`（最外层访问日志，带 request-id；在 Recovery 之外以便 panic 被恢复后仍记录到最终 5xx 状态）
2. `Recovery`（捕获一切 panic）
3. `request-id`（注入 context，供日志关联；`tracing.enabled=true` 时其后紧跟 `Tracing` span 中间件）
4. `CORS`
5. `body_limit`（`server.max_body_bytes` 413，请求体解析前）
6. `i18n` 语言解析（`?lang=` → `Accept-Language` → 默认；用户偏好由业务在鉴权后 `c.SetLang()` 覆盖）
7. `RateLimit`（ip 维度：在 Session/CSRF 与业务全局中间件之前；user/ip+user 维度在 post-auth 槽位）
8. `Session`（早于 CSRF；响应首次写出前同步 cookie）
9. `CSRF`（依赖 Session）
10. 用户全局中间件（`Router.Use`）
11. 组中间件（`Group`）
12. 路由级中间件（`Route.Middleware`）
13. 鉴权 + 权限（Router 按 `Route.Auth/Permissions` 自动插入）
14. `RateLimit`（user/ip+user post-auth 槽位）
15. 处理器

```go
func (r *Router) Use(mws ...MiddlewareFunc)                       // 全局
func (r *Router) Group(path string, mws ...MiddlewareFunc) *Group // 分组
func (g *Group) Auth() *Group                                     // 组内后续路由继承 AuthRequired
func (g *Group) AuthOptional() *Group                             // 组内后续路由继承 AuthOptional
func (g *Group) Guard(name string) *Group                         // 组内后续路由继承 guard
```

- 组级 `Auth/AuthOptional/Guard` 元数据在路由注册时复制到 `Route`,子组创建时继承父组设置;路由级 `.Auth()/.AuthOptional()/.Guard()` 覆盖组级值。鉴权/权限中间件仍按第 13 步插入,组中间件与路由级中间件执行顺序不变。

## 2. CORS

```go
type CorsConfig struct {
    AllowedOrigins   []string `mapstructure:"allowed_origins"`   // 白名单；"*" 与 AllowCredentials 互斥
    AllowedMethods   []string `mapstructure:"allowed_methods"`
    AllowedHeaders   []string `mapstructure:"allowed_headers"`
    ExposedHeaders   []string `mapstructure:"exposed_headers"`
    AllowCredentials bool     `mapstructure:"allow_credentials"`
    MaxAge           int      `mapstructure:"max_age"`           // 预检缓存（秒）
}
```

- 预检 `OPTIONS` 直接 204 返回并带 `Access-Control-*` 头；非白名单 origin 不返回 CORS 头。未匹配路由（404）与未显式注册 OPTIONS 的预检同样经过全局中间件链（`NoRoute` 链），因此 CORS/RequestID/AccessLog/BodyLimit 对 404 也生效。
- `*` 与 `AllowCredentials=true` 不能同用（浏览器限制，启动期校验）。

## 3. 限流

```go
type RateLimitConfig struct {
    Enabled    bool   `mapstructure:"enabled"`
    Driver     string `mapstructure:"driver"`      // memory|redis
    Requests   int    `mapstructure:"requests"`    // 窗口内请求数
    Window     string `mapstructure:"window"`      // 如 "1m"
    KeyBy      string `mapstructure:"key_by"`      // ip|user|ip+user
    TrustProxy bool   `mapstructure:"trust_proxy"` // 信任 X-Forwarded-For
}
```

- 算法：首版固定窗口（`INCR`+`EXPIRE`，redis 用 Lua 保证原子）；key 维度 ip（默认）/user/ip+user；user/ip+user 的身份键包含 Guard/TenantID/UserID（非空 scope 用 base64url 组件避免 `:` 碰撞）。
- 超限返回 `ErrRateLimit`（429）+ `Retry-After`；limiter 后端错误 fail-closed 返回 503（`rate limit unavailable`），不会因 Redis/存储故障放行请求。
- ip 维度在 Session/CSRF 之前运行，被 CSRF/鉴权拒绝的匿名请求同样计入桶且限流请求不创建 session。
- `TrustProxy=true` 时使用 Gin 的 `ClientIP()`（由 `server.trusted_proxies` 决定信任哪些反代，按 XFF 从右到左取真实客户端）；`false` 时仅用 TCP RemoteAddr。
- user/ip+user 维度在鉴权之后按身份计数；pre-auth IP 回退桶（`CheckFallback`）由 CSRF 拒绝、已知 413、权限拒绝和 `AuthRequired` 失败回调在返回 401/403/413 前调用，连续失败返回 429 + `Retry-After`。已通过鉴权的成功请求只计入 user 桶，不重复计入 IP 桶。
- 与 [captcha.md](captcha.md)「防刷」联用：验证码路由单独配更严窗口。

## 4. 表单方法伪装（MethodOverride）

HTML 表单原生只支持 GET/POST，SSR 表单要用 PUT/PATCH/DELETE 时，用隐藏字段 `_method` 指定真实方法（借鉴 Laravel）：

```go
// middleware/method_override.go
func MethodOverride() func(*http.Request)  // POST 时读 _method（query/body）覆盖为 PUT/PATCH/DELETE
```

- 只对 `POST` 生效，`_method` 取值白名单 `PUT/PATCH/DELETE`（其它忽略）；表单 body 在改写方法前解析，保证 `_csrf` 等后续字段仍可读。
- 经 `Router.UseBeforeRouting(middleware.MethodOverride())` 在路由匹配前改写，bootstrap 负责注册；预路由读取请求体受 `Router.SetMaxBodyBytes` 限制（已知超限返回 413，未知长度用 `MaxBytesReader` 限读）。
- 改写后的 PUT/PATCH/DELETE 仍为非安全方法，由 CSRF 中间件正常校验 token。
- 视图模板函数 `method_field`（[view.md](view.md)）生成 `<input type="hidden" name="_method" value="PUT">`。

## 5. 健康检查

内置匿名健康检查路由（不鉴权）：

- `GET /healthz`（liveness）：进程存活即 200；
- `GET /readyz`（readiness）：探测依赖（DB ping、Redis ping、queue 连接/建表、cron 运行态），全就绪 200，否则 503 + 明细；
- 两条健康路由以 `Route.Raw()` 注册，绕过全局中间件链（不创建 session、不校验 CSRF、不计入限流、不记访问日志），避免探针被限流或污染会话存储。`Route.Raw()` 仅供此类无副作用端点使用。

`serve` 启动后由编排/负载均衡探活；探针经 `bootstrap.RegisterProbe(name, fn)` 注册——DB/Redis 探针由 T8 内建，queue/cron 探针由 T13/T18 各自注册（见 core §3）。

## 6. 任务

- T27 CORS + 限流 + body_limit：`CorsConfig` 白名单/预检/`Access-Control-*` 头；`RateLimitConfig` 固定窗口（memory/redis，Lua 原子）+ `ErrRateLimit`(429) + `Retry-After`；`middleware/body_limit.go`（413）；纳入固定装配顺序。
- T34 路由增强：`Router.Resource`（7 CRUD）+ `Router.Fallback` + `middleware.MethodOverride`。
