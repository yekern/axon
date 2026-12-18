# HTTP、路由、响应与中间件

> 状态:已确认|日期:2026-12-17
> 关联代码:`router/`、`middleware/`、`http/`
> 契约:[core-architecture.md](../architecture/core-architecture.md)、[middleware.md](../architecture/middleware.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[server]
max_body_bytes = 8388608
trusted_proxies = ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]

[cors]
allowed_origins = ["http://localhost:3000"]
allowed_methods = ["GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"]
allowed_headers = ["Authorization", "Content-Type"]
exposed_headers = []
allow_credentials = false
max_age = 3600

[ratelimit]
enabled = true
driver = "memory"                # memory | redis
requests = 100
window = "1m"
key_by = "ip"                    # ip | user | ip+user
trust_proxy = false
```

- CORS `allowed_origins=["*"]` 不能与 `allow_credentials=true` 同时使用(启动校验拒绝)。
- `[ratelimit] key_by=user|ip+user` 在鉴权后按用户维度限流(user key 包含 Guard/TenantID/UserID,不同租户或 guard 不共享桶);CSRF 403、413、权限 403 与鉴权失败在返回前计入匿名 IP 回退桶(连续失败返回 429),已鉴权成功请求只计入 user 桶不重复计数;`driver=redis` 需要 `[redis]`/`[cache]` 可用,后端故障按 fail-closed 返回 503。

## 2. 路由注册

生成项目路由拆在 `app/routes/`,由 `routes.Register(r)` 统一调用;路由文件可继续按域拆 `web.go`/`api.go`/`admin.go` 等。

```go
// app/routes/api.go
func registerAPI(r *router.Router) {
    api := r.Group("/api")
    // 公开路由
    api.GET("/ping", h.Ping).Name("api.ping")
    api.POST("/echo", h.Echo).NoCSRF()

    // 受保护组：组内后续路由自动继承 AuthRequired + admin guard
    protected := api.Group("").Auth().Guard("admin")
    protected.GET("/me", h.Me)
    protected.GET("/admin", h.Admin).Perm("admin:all")
    // 组内单条路由可覆盖组级设置
    protected.GET("/optional", h.Optional).AuthOptional()
    protected.GET("/user-api", h.UserAPI).Guard("user")

    api.GET("/healthcheck", h.Check).Raw() // 绕过全局中间件(仅内部显式使用)
}
```

- `Group(path, mws...)`:分组前缀 + 组中间件;`r.Use(mws...)`:业务全局中间件(在框架固定链之后、组/路由中间件之前)。组级 `.Auth()`/`.AuthOptional()`/`.Guard(name)` 为后续加入该组的路由及之后创建的子组设置默认鉴权元数据;路由级 `.Auth()/.AuthOptional()/.Guard()` 可覆盖,权限码 `.Perm()` 与 `.Name()` 仍按路由声明;元数据在路由注册时快照,OpenAPI 安全声明与 CSRF 豁免自动沿用。
- 路由方法:`GET/POST/PUT/PATCH/DELETE/OPTIONS/HEAD`;链式元数据:`Auth()`、`AuthOptional()`、`Guard(name)`、`Perm(perms...)`、`Name(name)`、`Middleware(mws...)`、`NoCSRF()`、`Raw()`。
- 资源路由:`r.Resource("/posts", router.ResourceController{Index,Show,Store,Update,Destroy,...})`;拒绝未设置 action;PUT/PATCH 的 Update 路由名分别为`posts.update`/`posts.patch`;同名末段的不同前缀资源自动使用路径限定名(如`admin.users.index`);未匹配兜底:`r.Fallback(handler)`(GET/HEAD 404 自定义页)。
- 命名路由 URL:`c.URL().To("api.ping", nil)`;模板内 `{{url "api.ping"}}`。
- `.Raw()` 仅用于健康探针/特殊回调;与 `.Auth()/.AuthOptional()/.Guard()/.Perm()` 或 route/group middleware 组合会在启动期报错,不会静默丢弃安全链。路由在 Bootstrap 最终阶段显式 `Build`,Gin 路由冲突/缺工厂/重复路由都会启动失败;`Handler()` 首次请求前延迟物化,提前获取不会冻结后续路由。

## 3. 响应信封与错误码

```go
c.Success(data)
c.Success(list, c.Paginate(page, pageSize, total)) // page>=1,size=20 默认,最大100
c.SuccessCursor(list, c.CursorPaginate(limit, nextCursor, hasMore)) // 游标分页(limit 默认20/最大100;无下一页时自动清空 nextCursor)
c.SuccessCursor(list, c.CursorPaginate(limit, nextCursor, hasMore, total)) // 仅在查询启用 IncludeTotal 时传 total
c.Fail(http.ErrForbidden)
c.FailWithData(http.ErrBadRequest, map[string]string{"field": "invalid"})
```

统一信封:`{code, message, data?, pagination?, cursor?, request_id?}`;`code=0` 成功。`pagination` 用于 offset 分页;`cursor` 用于游标分页(`limit/next_cursor?/has_more/total?`),两者互斥。内置错误:

| 变量 | code | HTTP | 含义 |
|---|---|---|---|
| `http.ErrBadRequest` | 10001 | 422 | 参数/绑定/校验错误 |
| `http.ErrUnauthorized` | 10002 | 401 | 未登录/无效 token |
| `http.ErrForbidden` | 10003 | 403 | 无权限 |
| `http.ErrNotFound` | 10004 | 404 | 不存在 |
| `http.ErrRateLimit` | 10005 | 429 | 限流 |
| `http.ErrConflict` | 10006 | 409 | 冲突 |
| `http.ErrPayloadTooLarge` | 10007 | 413 | 请求体过大 |

业务错误:`&http.Error{Code: 20001, HTTP: 422, Message: "余额不足", MsgID: "..."}`(`MsgID` 由 `c.Fail` 按语言翻译)。

## 4. Handler 常用 Context 方法

```go
func (h *Handler) Show(c *router.Context) {
    id := c.Param("id")
    page := c.QueryIntDefault("page", 1)
    q := c.Query("q")
    body := c.PostForm("title")
    auth := c.GetHeader("Authorization")

    var in requests.Input
    if !in.Bind(c) { return }         // ShouldBind + 校验 + 422 本地化错误

    idn := c.Identity()               // *support.Identity(nil 表示未登录)
    ok := c.Can("update", post)       // Policy 优先,回退 RBAC
    lang := c.Lang(); c.SetLang("en")
    msg := c.T("welcome", "Name", "Axon")
    rid := c.RequestID()
    c.Header("X-Custom", "1")
    c.JSON(200, gin.H{"ok": true})    // 也保留完整 gin.Context 能力
}
```

## 5. 固定中间件顺序与含义

bootstrap 固定装配:

0. `MethodOverride`(预路由):先检查 query `_method`,无覆盖时才在 `server.max_body_bytes`/1MiB 预解析上限内检查 urlencoded/multipart body,并恢复 `req.Body`/`GetBody` 保证未改写请求的原始 body 可读;multipart 在内存中检查 `_method`,预路由不调用 `ParseMultipartForm`(不落盘);有效值改写 POST→PUT/PATCH/DELETE。
1. `AccessLog`:访问日志(request_id/method/path/query/status/latency/client_ip),在 Recovery 外以记录最终 5xx。
2. `Recovery`:panic 恢复,记录堆栈并返回 `ErrInternal` 500 信封。
3. `RequestID`:生成/透传 `X-Request-ID`,写入请求 context 供 logger 关联。
4. `Tracing`:仅 `[tracing] enabled=true` 时插入 gin span(提取/注入 W3C traceparent)。
5. `CORS`:预检/跨域响应头。
6. `BodyLimit`:`server.max_body_bytes` 超限返回 413(解析请求体前)。已知 `Content-Length` 超限的普通路由会在此之前直接 413(不进入 CORS/Request-ID/AccessLog/Session 链,避免放大开销);未知长度由 `MaxBytesReader` 在读取时截断;`Raw()` 路由仍受 `MaxBytesReader` 限制。
7. `Lang`:`?lang=` → `Accept-Language` → `i18n.default`。
8. `RateLimit`(ip 维度):在 Session/CSRF 之前执行,CSRF/413 拒绝的匿名请求仍计入限流且被限流请求不创建 session;user/ip+user 的 pre-auth IP 回退覆盖 CSRF/413/权限/鉴权失败,post-auth 按 user 计数;限流后端故障返回 503 fail-closed。
9. `Session`:请求内懒加载 session;无 cookie 不写 cookie/缓存;仅 `Set/Delete/Touch` 或 CSRF token 生成标记 dirty 后在响应写出前同步 cookie、请求结束 Save;未修改请求不下发 `Set-Cookie`。
10. `CSRF`:安全方法不强制创建 session/token;写请求校验 token,无 session/token 或绑定不符直接 403 且不创建 session;Bearer 请求豁免;`Route.NoCSRF()` 显式豁免;模板 `{{csrf}}` 按需生成 token。
11. 业务全局 `r.Use(...)` → Group 中间件 → Route 中间件 → 鉴权/权限 → `RateLimit`(user/ip+user post-auth)→ 处理器;`.Auth()` 校验失败、权限拒绝、已知超限 413、CSRF 拒绝时先执行 pre-auth IP 回退检查(超限返回 429,后端故障返回 503),再返回原 401/403/413;已鉴权成功请求只计 user 桶。

- 健康检查(匿名、`Raw` 绕过上述中间件):`GET /healthz` 恒 200;`GET /readyz` 运行所属 `Application` 的 DB/Redis/queue/cron 探针,全就绪 200,否则 503 + `checks` 明细。`app.RegisterProbe(name, fn)` 可追加探针;兼容入口 `bootstrap.RegisterProbe` 委托活跃 Application。panic 探针会被 recover 为失败项返回 503。

## 6. 示例与验证

- 生成项目:`app/routes/{routes,web,api,ws}.go`、`internal/handlers/{home,ping,auth}.go`;`/prefs` 演示表单 CSRF;`/api/echo` 演示 `BindAndValidate`;`/api/me` 演示 `.Auth()`;`/ws` 演示 `Upgrade().Auth()`。
- 手动验证(先启动 `go run . serve`):
  ```bash
  go run . routes:list
  curl -i http://127.0.0.1:8080/healthz
  curl -i http://127.0.0.1:8080/readyz
  curl -i -X POST http://127.0.0.1:8080/api/echo -H 'Content-Type: application/json' -d '{}'
  ```

## 7. 注意

- `c.Redirect` 为 gin 方法;`c.RedirectToRoute(name, params)` 按命名路由跳转。
- 文件上传由 `c.FormFile`/`c.SaveUploadedFile` 等 gin 能力处理,再调用 `storage` 驱动持久化。
- 不需要全局中间件(探针/特殊回调)才使用 `Route.Raw()`;业务路由一般不要使用,且 Raw 路由禁止组合 Auth/Guard/Perm/route middleware。
