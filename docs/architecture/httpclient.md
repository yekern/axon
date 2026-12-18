# HTTP 客户端（httpclient）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`httpclient/`
> 契约：[framework-overview.md](framework-overview.md) §6（`HttpClientConfig`）
> 取代：无｜被取代：无

## 1. 需求

出站 HTTP 调用（第三方 API、内部服务间调用）需要：默认超时（避免 net/http 零超时坑）、重试、JSON 便捷、日志与 request-id 传播、连接池配置。

## 2. 设计（resty 底座 + 薄封装）

选型 `github.com/go-resty/resty/v2`（net/http 之上的事实标准客户端）。**不重写客户端**，框架做「配置 + 横切」薄层：

```go
// httpclient/client.go
type Client struct {
    r *resty.Client
}

func New(cfg config.HttpClientConfig, log *zap.Logger) *Client
func (c *Client) Get(ctx context.Context, url string, result any) error
func (c *Client) Post(ctx context.Context, url string, body any, result any) error
func (c *Client) Put(ctx context.Context, url string, body any, result any) error
func (c *Client) Delete(ctx context.Context, url string, result any) error
func (c *Client) R(ctx context.Context) *resty.Request  // 逃逸口：复杂请求回退 resty 链式
```

- **默认超时**：`timeout`（整体，覆盖 `Get/Post/Put/Delete` 的所有重试尝试）+ `connect_timeout`（连接），杜绝 net/http 零超时。`R(ctx)` 逃逸口保留调用方 ctx（可自行 `context.WithTimeout` 控制整体），底层 http.Client 超时按单次尝试兜底。
- **重试**：`retry` 次数 + 指数退避（`retry_wait`→`retry_max_wait`）；默认只对幂等方法（GET/HEAD/PUT/DELETE）重试，POST 需显式开启（防重复副作用）。
- **request-id 传播**：从 `ctx` 取 [logger.md](logger.md) 的 request-id，设 `X-Request-ID` 头，打通链路。
- **日志**：`logger` 注入——请求/响应在 debug 记一条（URL/method/status/耗时），响应体与敏感头（Authorization）不打（对齐 [logger.md](logger.md) 脱敏）。
- **JSON 便捷**：`Get/Post/Put/Delete` 自动 `Content-Type: application/json` + 序列化/反序列化；非 2xx 返回错误（含 status + body 摘要）。
- **响应硬上限**：`max_response_bytes`（默认 10 MiB，`<=0` 配置校验拒绝）通过 resty `SetResponseBodyLimit` 对 2xx/4xx/5xx 普通响应统一生效；超限在限制处中止读取、不将完整 body 读入内存、不重试，返回包含上限字节数的明确错误（保留 `resty.ErrResponseBodyTooLarge` 可 `errors.Is`）。
- **TLS**：`skip_verify`（仅测试/联调用）；客户端证书首版不做。
- **逃逸口**：`R(ctx)` 返回预配置（超时/重试/日志/request-id）的 `*resty.Request`，复杂场景（multipart、自定义头、原始 body）直接链式，不锁死。`retry>0` 时首次请求会把 `io.Reader` body 缓冲到内存（上限 1 MiB）以支持重放；缓冲循环响应请求 context/deadline，并在成功、超限、读取错误、取消路径关闭原始 `io.ReadCloser`（恰好一次）；阻塞 reader 若需要被取消应实现 `io.Closer`，否则应使用 `retry=0` 流式上传或提供可取消 reader。multipart 文件/字段 reader 在首次生成 body 后由请求作用域状态在重试间快照重放，不依赖 Resty `RetryResetReaders`，避免发送前错误 + 用户 retry condition 触发空指针 panic。`retry=0` 时自定义 reader body 不缓冲，经请求 context 状态交给传输层流式上传；tracing/clone transport 与重定向沿用请求 context 中的同一状态，不使用可被外部伪造的内部 header。客户端级 `max_response_bytes` 与 SafeURL 策略同样作用于逃逸口请求。
- **SafeURL(默认开启)**：自定义 `safeRoundTripper` 在请求前校验 scheme allowlist 与 host allowlist;自定义 `DialContext` 在 dial 时解析一次主机名、逐 IP 校验并直接连接校验后的 IP(DNS 钉扎防 rebinding),默认阻断 loopback/private/link-local/multicast/unspecified/CGNAT/benchmark/保留地址及 IPv4-mapped IPv6,云元数据地址始终阻断(`allow_private_ips` 也不放行);`CheckRedirect` 逐跳重校验、限制跳数、禁止 HTTPS→HTTP 降级并在跨 origin 时剥离敏感请求头。策略拒绝返回 `ErrUnsafeURL` 且不重试。为避免环境代理绕过 dial-time 目标校验,SafeURL 客户端不使用 `HTTP(S)_PROXY`。
- **信任边界**：SafeURL 覆盖常见 SSRF 向量,但仍会对任意公网主机发起请求(除非配置 `allowed_hosts`),不是 DLP/内容安全方案;处理不可信用户 URL 时应配置最小 `allowed_hosts`、保持 `allow_private_ips=false`,且业务不得通过 `HTTPClient()` 改写 transport/CheckRedirect 绕过策略。

## 3. 配置

```go
type HttpClientConfig struct {
    Timeout        int    `mapstructure:"timeout"`         // 整体超时（秒），默认 10
    ConnectTimeout int    `mapstructure:"connect_timeout"` // 连接超时（秒），默认 3
    Retry          int    `mapstructure:"retry"`           // 重试次数，默认 2
    RetryWait      string `mapstructure:"retry_wait"`      // 退避初始，默认 "200ms"
    RetryMaxWait   string `mapstructure:"retry_max_wait"`  // 退避上限，默认 "2s"
    MaxIdleConns int `mapstructure:"max_idle_conns"`
    MaxIdlePerHost int `mapstructure:"max_idle_conns_per_host"`
    MaxResponseBytes int64 `mapstructure:"max_response_bytes"` // 响应体硬上限；默认 10 MiB，<=0 校验拒绝
    AllowedSchemes []string `mapstructure:"allowed_schemes"` // 默认 http,https
    AllowedHosts []string `mapstructure:"allowed_hosts"` // 空=任意主机；支持 exact / *.suffix
    AllowPrivateIPs bool `mapstructure:"allow_private_ips"` // 可信内网显式开启；云元数据始终阻断
    MaxRedirects int `mapstructure:"max_redirects"` // 默认 10；负数校验拒绝
    SkipVerify bool `mapstructure:"skip_verify"` // 跳过 TLS 校验（仅测试/联调）
}
```

```toml
[http_client]
timeout = 10
connect_timeout = 3
retry = 2
retry_wait = "200ms"
retry_max_wait = "2s"
max_idle_conns = 100
max_idle_conns_per_host = 10
max_response_bytes = 10485760
allowed_schemes = ["http", "https"]
allowed_hosts = []
allow_private_ips = false
max_redirects = 10
skip_verify = false
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-26 | HTTP 客户端 | resty 底座 + 框架薄封装（默认超时/重试/日志/request-id/JSON）；不重写客户端 |

## 5. 任务

- T31 HTTP 客户端：resty 封装（默认超时/重试退避/JSON 便捷/request-id 传播/日志脱敏/连接池/TLS skip_verify）+ `R(ctx)` 逃逸口。
- T75 HTTPClient SafeURL/SSRF 策略:scheme/host allowlist、IP 阻断、dial-time DNS 钉扎、重定向降级/跨域凭据防护,覆盖 `R(ctx)`。
