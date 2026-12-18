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
allowed_schemes = ["http", "https"] # SafeURL scheme allowlist(只支持 http/https)
allowed_hosts = []              # 空 = 任意主机(仍受 IP 策略约束);支持 exact 与 *.suffix
allow_private_ips = false       # 仅可信内网显式开启;云元数据地址始终阻断
max_redirects = 10              # 最大重定向跳数;<=0 使用默认 10
skip_verify = false    # 仅测试/联调;production 启动校验拒绝 true
```

- bootstrap 构建 `*httpclient.Client` 并注册关闭空闲连接 hook;`app.HTTPClient()` 获取。
- `[tracing] enabled=true` 时 bootstrap 自动给客户端加 OTel 传输埋点。
- 响应体硬上限:`max_response_bytes` 通过 resty `SetResponseBodyLimit` 对 2xx/4xx/5xx 普通响应统一生效;超限在限制处中止、不把完整 body 读入内存、不参与重试,错误明确包含 `max_response_bytes` 上限。
- **SafeURL(默认开启)**:所有请求(含 `R(ctx)` 逃逸口)在发送前校验 scheme 与 host allowlist;dial-time 对解析后的 IP 复核并直接钉扎已校验 IP(避免 DNS rebinding),默认阻断 loopback/private/link-local/multicast/unspecified/CGNAT/benchmark/保留地址及 IPv4-mapped IPv6,云元数据地址(如 `169.254.169.254`、`fd00:ec2::254`、`100.100.100.200`)即使 `allow_private_ips=true` 也始终阻断。被策略拒绝返回 `httpclient.ErrUnsafeURL`(可 `errors.Is`)且不重试。
- SafeURL 开启时忽略环境代理(`HTTP_PROXY`/`HTTPS_PROXY`),否则目标地址会绕过 dial-time 校验;需要出站代理请由业务侧用受控 transport 评估后使用。内部服务/本地测试若确实需要私网/回环目标,显式设置 `allow_private_ips=true` 并用 `allowed_hosts` 收窄范围。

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
- **重定向防护**:`CheckRedirect` 逐跳执行同一 SafeURL 策略,限制最大跳数,禁止 HTTPS→HTTP 降级;跨 origin(host/port/scheme 变化)重定向剥离 `Authorization`/`Proxy-Authorization`/`Cookie`/`X-Api-Key` 等敏感请求头,同 origin 重定向保留。被拒绝的重定向返回 `httpclient.ErrUnsafeURL`。
- **信任边界**:SafeURL 默认阻止常见 SSRF 目标并提供 host allowlist,但它不是完整内容安全/DLP 方案,且仍会对公网任意主机发起请求(除非配置 `allowed_hosts`)。处理不可信用户 URL 时仍建议配置严格 `allowed_hosts`、保持 `allow_private_ips=false`(不要为不可信输入开启私网访问),并避免业务代码/middleware 直接改写 `HTTPClient().Transport` 或 `CheckRedirect` 绕过策略。

## 3. 复杂请求(逃逸口)

`R(ctx)` 返回 `*resty.Request`,可自由设置 header/query/body/重试条件;调用方 ctx 原样绑定(未改身份),`timeout` 配置按单次尝试生效(整体超时由调用方 ctx 控制):

- **请求体重放上限**:`retry>0` 时 `io.Reader` body 在首次尝试前被缓冲以支持重放,内部上限 1 MiB;超过上限直接返回清晰错误且不发送请求(不会无界 `io.ReadAll`,也不会重新读取或发送部分 body)。缓冲期间响应请求 ctx/deadline,并在成功/超限/读取错误/取消路径关闭原始 `io.ReadCloser`(恰好一次);阻塞 reader 需实现 `io.Closer` 才能被取消,否则应使用 `retry=0` 流式上传或提供可取消 reader。`retry=0` 时自定义 reader body 通过 transport 直接流式上传,不整包缓冲;上传大文件请使用 `retry=0` 的客户端。multipart 的 reader 文件/字段在首次尝试生成完整 multipart body 后由请求作用域快照在重试间重放;发送前错误(非法 URL/非法 body/multipart reader 错误等)配合 retry condition 会返回明确错误,不会触发 resty 空响应 panic。`retry=0` 的流式 body 经请求 context 传递,兼容 tracing/clone transport 下的 301/302/303 重定向;307/308 仍按 net/http 语义无法自动重放(返回原响应)。

```go
resp, err := client.R(ctx).
    SetHeader("X-Api-Key", "secret").
    SetQueryParam("page", "1").
    SetBody(map[string]any{"name": "alice"}).
    AddRetryCondition(func(r *resty.Response, err error) bool {
        // 仅 POST/PATCH 需要显式开启重试;发送前错误时 r 可能为 nil
        return err != nil || (r != nil && r.StatusCode() >= 500)
    }).
    Post("https://api.example.com/users")
```

## 4. 示例与验证

- 生成项目:`examples/storage_http.go` 的 `HTTPGetDemo(app, ctx, url, &out)`。
- 测试:`go test ./httpclient` 覆盖超时/重试/幂等条件、发送前错误 + retry condition 不 panic、请求状态不可被 header 伪造、retry>0 reader/multipart 重放与超限拒绝、reader Close/context 取消、无 retry 大 body 流式上传与 clone transport 重定向、整体超时、context/request-id 透传、错误脱敏、TLS skip_verify。

## 5. 注意

- `R(ctx)` 的生命周期/取消由调用方控制,使用 `context.WithTimeout` 管理整体超时;`max_response_bytes` 与 SafeURL 策略同样作用于 `R(ctx)`(可按请求用 resty `SetResponseBodyLimit` 收紧,但不要绕过客户端硬上限或改写 transport/CheckRedirect)。
- `skip_verify=true` 仅用于 local/dev 测试,production 启动会直接拒绝;生产日志会记录脱敏后的 URL,不要拼接明文密钥到 URL query。
- 请求体默认 JSON(`Content-Type: application/json`);需要 form/multipart 时用 `R(ctx)` 设置。
- SafeURL 默认开启且以 `allow_private_ips=false` 运行;仅可信内网/本地测试显式开启私网访问,并用 `allowed_hosts` 做最小授权。云元数据地址始终阻断。
