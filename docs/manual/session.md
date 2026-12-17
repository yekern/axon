# 会话(session)

> 状态:已确认|日期:2026-12-17
> 关联代码:`session/`、`middleware/session.go`、`router/context_session.go`
> 契约:[session.md](../architecture/session.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[session]
cookie_name = "axon_session"
ttl = 7200                     # 秒
http_only = true
secure = false                 # 生产 HTTPS 设 true
same_site = "lax"              # lax | strict | none;none 需要 secure=true
domain = ""
path = "/"
```

Session 数据存当前 `[cache]` 后端(cookie 仅存不透明随机 ID),多实例部署需 `[cache] driver=redis|database` 且 `[redis]`/DB 共享。

## 2. 接入

bootstrap 的 assemble 在 session manager 构造后自动安装:

- `middleware.MethodOverride()` 预路由
- `middleware.Session(sessionMgr)`(在 CSRF 之前)
- `middleware.CSRF(cfg.Csrf)`

请求结束 middleware 会自动 `Save`(合并并发请求的 pending delta、刷新 TTL、按需刷新/清除 cookie)。手工 router 可自行 `r.Use(middleware.Session(sessionMgr))`。

## 3. 在 Handler 中使用

```go
func Login(c *router.Context) {
    s := c.Session()
    if s == nil { // 未安装 session 中间件
        c.Fail(http.ErrInternal)
        return
    }
    s.Set("uid", "u1")
    s.Set("flash", "welcome")
    // 登录/提权后建议轮换 session ID 防会话固定
    if err := s.Regenerate(); err != nil { c.Fail(http.ErrInternal); return }
    c.Success(nil)
}

func Me(c *router.Context) {
    s := c.Session()
    if s == nil { c.Fail(http.ErrInternal); return }
    v, ok := s.Get("uid")
    uid, _ := v.(string)
    if !ok || uid == "" { c.Fail(http.ErrUnauthorized); return }
    s.Delete("flash")
    c.Success(map[string]any{"uid": uid, "session_id": s.ID()})
}

func Logout(c *router.Context) {
    s := c.Session()
    if s != nil { _ = s.Destroy() } // 删除 store 数据并清 cookie
    c.Success(nil)
}
```

可用方法:`ID()`、`Get/Set/Delete`、`Save()`、`Destroy()`、`Regenerate()`。

## 4. 示例与验证

- 生成项目:`views/prefs.html` + `internal/handlers/home.go` 的 `GET/POST /prefs` 演示 session 保存 `theme`;请求结束后下一次请求仍可读取。
- 验证:启动 `go run . serve`,GET `/prefs` 得到 session cookie;POST 后查看响应 `Set-Cookie: axon_session=...` 并与 session 存储中的键 `session:<id>` 对应。

## 5. 注意

- Session 值以 JSON 编码后存入 cache(整体 map 序列化);读回时嵌套结构变为 `map[string]any`、数字变为 `float64`,需要具体类型请在业务侧转换或用 `crypt`/显式序列化。redis/database 缓存后端对该 JSON 字符串再做 gob 存储,不需要为 session 值单独 `gob.Register`。
- `SameSite=None` 必须同时 `secure=true`(启动校验),生产环境 HTTPS 下设置 `secure=true`。
- 并发请求对同一 session 的修改通过 per-session 锁合并;不要依赖读取后长期持有旧 `Session` 对象做跨请求写入。
