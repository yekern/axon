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
max_response_bytes = 10485760  # 响应体硬上限(字节,默认 10 MiB;<=0 启动校验拒绝)
skip_verify = false    # 仅测试/联调;生产请保持 false
```

- bootstrap 构建 `*httpclient.Client` 并注册关闭空闲连接 hook;`app.HTTPClient()` 获取。
- `[tracing] enabled=true` 时 bootstrap 自动给客户端加 OTel 传输埋点。
- 响应体硬上限:`max_response_bytes` 通过 resty `SetResponseBodyLimit` 对 2xx/4xx/5xx 普通响应统一生效;超限在限制处中止、不把完整 body 读入内存、不参与重试,错误明确包含 `max_response_bytes` 上限。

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
- 默认重试仅启用幂等方法(GET/HEAD/PUT/DELETE)+ 指定状态码;超时/取消不重试;响应体超过 `max_response_bytes` 也不重试。
- **信任边界(重要)**:`HTTPClient` 仅用于**服务端可信目标**(内部服务、固定第三方 API)。它不提供 SSRF 防护:没有 scheme/host/IP/私网地址 allowlist、默认跟随跨主机/降级重定向、不做 DNS rebinding 钉扎。**禁止直接请求用户提供的 URL**;若业务必须访问不可信 URL,应用层必须在校验 scheme/host/IP 白名单、阻断私网/环回/链路本地地址、限制重定向目标并处理 DNS 重新解析之前不得发起请求(完整 SafeURL 策略留后续版本)。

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

- `R(ctx)` 的生命周期/取消由调用方控制,使用 `context.WithTimeout` 管理整体超时;`max_response_bytes` 同样作用于 `R(ctx)`(可按请求用 resty `SetResponseBodyLimit` 收紧,但不要绕过客户端硬上限)。
- `skip_verify=true` 仅用于测试;生产日志会记录脱敏后的 URL,不要拼接明文密钥到 URL query。
- 请求体默认 JSON(`Content-Type: application/json`);需要 form/multipart 时用 `R(ctx)` 设置。
- 不要把本客户端当作不可信 URL 的安全抓取器;完整 SSRF/SafeURL/重定向与 DNS 钉扎尚未实现。
