# Cookie(业务 cookie 封装)

> 状态:已确认|日期:2026-12-17
> 关联代码:`cookie/`、`config/cookie.go`、`app_cookie.go`、`router/context_cookie.go`
> 契约:[cookie.md](../architecture/cookie.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[cookie]
path = "/"
domain = ""
secure = false                 # 生产 HTTPS 设 true
http_only = true
same_site = "lax"              # lax | strict | none
max_age = 0                    # 秒;0 表示会话 cookie
```

- 与 `[session]` 独立:session 的 cookie 仍由 `SessionConfig` 管理,本配置只服务业务 cookie(`c.Cookies()`)。
- 启动校验:非法 `same_site` 拒绝启动;`same_site=none` 要求 `secure=true`;`max_age>=0`。

## 2. 接入

bootstrap 在 `crypt.NewCipher(app.key)` 之后构造 `cookie.Manager` 并注入每个请求的 `Context`;handler 通过:

```go
mgr := c.Cookies() // *cookie.Manager;未装配时为 nil
```

也可在 Provider/CLI 中使用 `app.Cookie()` 直接构造 manager 操作 `*gin.Context`。

## 3. 基本读写

```go
func SavePrefs(c *router.Context) {
    mgr := c.Cookies()
    if mgr == nil { c.Fail(http.ErrInternal); return }

    // 设置(使用 manager 默认属性)
    if err := mgr.Set(c.Context, "theme", "dark"); err != nil {
        c.Fail(http.ErrInternal); return
    }

    // 单次覆盖属性
    _ = mgr.Set(c.Context, "lang", "zh",
        cookie.WithMaxAge(30*24*3600),
        cookie.WithSameSite("strict"),
        cookie.WithHttpOnly(true),
        cookie.WithPath("/api"),
    )

    // 读取(缺失返回 "", false)
    if theme, ok := mgr.Get(c.Context, "theme"); ok {
        c.Success(map[string]any{"theme": theme})
    }
}

func DeletePrefs(c *router.Context) {
    _ = c.Cookies().Delete(c.Context, "theme") // Max-Age=-1 + 过期时间
}
```

可用选项:`WithPath/WithDomain/WithMaxAge/WithHttpOnly/WithSecure/WithSameSite`;`Set` 会校验 cookie 名称/值(非法值报错),同一请求内重复 Set 同名 cookie 会替换已有 `Set-Cookie` 头而不是追加重复头。

## 4. 签名与加密 cookie

```go
// HMAC-SHA256 签名防篡改(可被客户端看到内容但不可修改)
_ = mgr.SetSigned(c.Context, "uid", "42")
uid, ok := mgr.GetSigned(c.Context, "uid") // 篡改/缺失 => ("", false)

// AES-256-GCM 加密(内容保密 + 防篡改;版本前缀兼容密钥轮换)
_ = mgr.SetEncrypted(c.Context, "prefs", "theme=dark&lang=zh")
prefs, ok := mgr.GetEncrypted(c.Context, "prefs")
```

- 签名格式:`base64url(value).base64url(HMAC(payload))`,恒定时间比较;新签名始终使用当前 key,`GetSigned` 会依次用 keyring 的当前及 previous 密钥验证(T82:旧 key 签发的 cookie 在轮换后仍有效,旧 key 不匹配新 key 签名)。加密复用 `app.key` keyring,密文为 `v3:<key-id>:...`,同时兼容读取旧 `v1/v2` 密文。
- 签名/加密依赖 `app.Cipher()`,bootstrap 已自动装配;自定义环境未装配 cipher 时返回 `cookie.ErrNoCipher`。
- 单个 cookie 受浏览器 ~4KB 限制,不适合大对象。

## 5. 示例与验证

- 生成项目:`internal/handlers/home.go` + `views/prefs.html`:`SavePrefs` 同时写 session `theme` 和 cookie `theme`(`max_age` 30 天),GET `/prefs` 先读 session 再回退 cookie。
- 运行 `go run . serve`,POST `/prefs` 后检查响应 `Set-Cookie: theme=dark; Path=/; Max-Age=...; HttpOnly; SameSite=Lax`,后续 GET 携带 cookie 可见。

## 6. 注意

- `c.Cookies()` 与内嵌 gin 的 `c.Cookie`/`c.SetCookie` 不冲突;需要 gin 原生能力仍可直接使用。
- 修改 cookie 的安全属性(Path/Domain)时,删除也要传相同 `WithPath`/`WithDomain`,否则浏览器不会清除旧 cookie。
- Session cookie 不要用 `cookie.Manager` 修改;请使用 `[session]` 配置与 `s.Regenerate/Destroy`。
