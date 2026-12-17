# HTTP 客户端(httpclient)

> 状态:已确认|日期:2026-12-17
> 关联代码:`httpclient/`、`config/http.go`、`app_httpclient.go`
> 契约:[httpclient.md](../architecture/httpclient.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[http_client]
timeout = 10           # 整体超时(秒;便捷方法跨重试总超时)
connect_timeout = 3    # 连接超时(秒;per attempt)
retry = 2              # 重试次数;仅幂等 GET/HEAD/PUT/DELETE + 408/429/5xx
retry_wait = "200ms"
retry_max_wait = "2s"
max_idle_conns = 100
max_idle_conns_per_host = 10
skip_verify = false    # 仅测试/联调;生产请保持 false
```

- bootstrap 构建 `*httpclient.Client` 并注册关闭空闲连接 hook;`app.HTTPClient()` 获取。
- `[tracing] enabled=true` 时 bootstrap 自动给客户端加 OTel 传输埋点。

## 2. 便捷方法

```go
type User struct { ID int `json:"id"`; Name string `json:"name"` }

client := app.HTTPClient()
ctx := context.Background()

var user User
err := client.Get(ctx, "https://api.example.com/users/1", &user)

var created User
err = client.Post(ctx, "https://api.example.com/users", map[string]any{"name": "alice"}, &created)
err = client.Put(ctx, "https://api.example.com/users/1", map[string]any{"name": "bob"}, &created)
err = client.Delete(ctx, "https://api.example.com/users/1", nil)

// 非 2xx 返回 *httpclient.Error(含 StatusCode/Status/Sanitized body 摘要)
var apiErr *httpclient.Error
if errors.As(err, &apiErr) {
    // apiErr.StatusCode / apiErr.Method / apiErr.URL
}
```

- `ctx` 中的 request_id 会自动写入 `X-Request-ID` 请求头;URL query 在日志/错误中脱敏(secret/token/password 等打码)。
- 便捷方法整体超时:若调用方 ctx 无 deadline 或更宽松,应用 `timeout` 作为跨重试总 deadline;每次尝试还受 `http.Client.Timeout` 约束。
- 默认重试仅启用幂等方法(GET/HEAD/PUT/DELETE)+ 指定状态码;超时/取消不重试。

## 3. 复杂请求(逃逸口)

`R(ctx)` 返回 `*resty.Request`,可自由设置 header/query/body/重试条件;调用方 ctx 原样绑定(未改身份),`timeout` 配置按单次尝试生效(整体超时由调用方 ctx 控制):

```go
resp, err := client.R(ctx).
    SetHeader("X-Api-Key", "secret").
    SetQueryParam("page", "1").
    SetBody(map[string]any{"name": "alice"}).
    AddRetryCondition(func(r *resty.Response, err error) bool {
        // 仅 POST/PATCH 需要显式开启重试
        return err != nil || r.StatusCode() >= 500
    }).
    Post("https://api.example.com/users")
```

## 4. 示例与验证

- 生成项目:`examples/storage_http.go` 的 `HTTPGetDemo(app, ctx, url, &out)`。
- 测试:`go test ./httpclient` 覆盖超时/重试/幂等条件、整体超时、context/request-id 透传、错误脱敏、TLS skip_verify。

## 5. 注意

- `R(ctx)` 的生命周期/取消由调用方控制,使用 `context.WithTimeout` 管理整体超时。
- `skip_verify=true` 仅用于测试;生产日志会记录脱敏后的 URL,不要拼接明文密钥到 URL query。
- 请求体默认 JSON(`Content-Type: application/json`);需要 form/multipart 时用 `R(ctx)` 设置。
