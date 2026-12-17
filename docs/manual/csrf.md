# CSRF 防护

> 状态:已确认|日期:2026-12-17
> 关联代码:`csrf/`、`middleware/csrf.go`、`router/context_view.go`
> 契约:[session.md](../architecture/session.md) §2
> 取代:无|被取代:无

## 1. 配置

```toml
[csrf]
enabled = true
header_name = "X-CSRF-Token"
field_name = "_csrf"
safe_methods = ["GET", "HEAD", "OPTIONS", "TRACE"]
```

## 2. 默认行为

bootstrap 在 Session 中间件之后自动装配 `middleware.CSRF`:

- 安全方法(GET/HEAD/OPTIONS/TRACE):确保 session 中存在 CSRF token,并在请求中放行。
- 写方法(POST/PUT/PATCH/DELETE):要求 session 中存在 token 且请求提供 token,校验失败返回 **403** 统一错误信封(fail-closed)。
- token 读取顺序:请求头 `X-CSRF-Token`(由 `csrf.header_name` 决定)→ 表单字段 `_csrf`(由 `csrf.field_name` 决定)。
- **Bearer 豁免**:请求带 `Authorization: Bearer ...` 时直接跳过 CSRF(无状态 JWT API 天然免疫)。
- **显式豁免**:路由链式 `.NoCSRF()`(服务端回调/公开无 cookie 写接口)。

## 3. 在页面表单中使用

生成项目 `views/prefs.html` 是完整示例:

```html
<form method="post" action="/prefs">
  <input type="hidden" name="_csrf" value="{{csrf}}">
  <button type="submit">Save</button>
</form>
```

- `{{csrf}}` 由 `view.Render` 绑定到当前 session 的 CSRF token;`{{method_field "PUT"}}` 生成隐藏 `_method` 用于 HTML 表单模拟 PUT/PATCH/DELETE(需 `middleware.MethodOverride`,bootstrap 已装配)。
- 表单 POST 自动被 MethodOverride/CSRF 中间件处理;handler 无需手动校验 token。

## 4. 在 AJAX/API 请求中使用

```js
// 页面渲染时把 token 放到 meta 或 JS 变量
const token = document.querySelector('meta[name="csrf-token"]').content;
await fetch("/api/profile", {
  method: "POST",
  headers: {"Content-Type": "application/json", "X-CSRF-Token": token},
  credentials: "include",
  body: JSON.stringify({name: "alice"}),
});
```

- 若是纯 Bearer token API(不带 cookie):`Authorization: Bearer <jwt>` 即可,无需 CSRF token。
- 公开写接口(无 session 鉴权,如生成项目 `POST /api/echo`):路由显式 `.NoCSRF()`。
- 服务端回调/Webhook(无浏览器 cookie):`.NoCSRF()` 或独立路由/中间件配置。

## 5. 路由示例

```go
// 默认:受 CSRF 保护(需要页面先 GET 拿到 token + session cookie)
r.POST("/prefs", home.SavePrefs)

// Bearer API:自动豁免
r.POST("/api/articles", articles.Create).Auth()

// 公开演示/回调:显式豁免
r.POST("/api/echo", echo.Route).NoCSRF()
```

若不想全局启用,将 `[csrf] enabled=false`(仅建议非浏览器 API 场景)。

## 6. 示例与验证

生成项目 `/prefs`(先启动 `go run . serve`):

```bash
# 1) GET 拿到 session cookie + 页面中的 _csrf token
curl -c cookies.txt http://127.0.0.1:8080/prefs -o prefs.html
csrf=$(grep -o 'name="_csrf" value="[a-f0-9]*"' prefs.html | sed -E 's/.*value="([a-f0-9]+)"/\1/')
# 2) POST 带上 cookie 和 token(缺少会 403)
curl -i -b cookies.txt -X POST http://127.0.0.1:8080/prefs -d "_csrf=$csrf&theme=dark"
```

## 7. 注意

- `Session.Regenerate()` 会轮换 session ID,旧 CSRF token 绑定旧 ID;下个渲染 `{{csrf}}` 时会按新 session ID 自动轮换 token。
- 无 session 的写请求默认 403(fail-closed);如果你的 API 无 cookie 鉴权,请用 Bearer 或显式 `.NoCSRF()`。
- CSRF 只防浏览器 cookie 自动携带导致的跨站请求,不替代鉴权/权限。
