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
- **TLS**：`skip_verify`（仅测试/联调用）；客户端证书首版不做。
- **逃逸口**：`R(ctx)` 返回预配置（超时/重试/日志/request-id）的 `*resty.Request`，复杂场景（multipart、自定义头、原始 body）直接链式，不锁死。`retry>0` 时首次请求会把 `io.Reader` body 缓冲到内存以支持重放；`retry=0` 时不缓冲，保留流式上传行为。

## 3. 配置

```go
type HttpClientConfig struct {
    Timeout        int    `mapstructure:"timeout"`         // 整体超时（秒），默认 10
    ConnectTimeout int    `mapstructure:"connect_timeout"` // 连接超时（秒），默认 3
    Retry          int    `mapstructure:"retry"`           // 重试次数，默认 2
    RetryWait      string `mapstructure:"retry_wait"`      // 退避初始，默认 "200ms"
    RetryMaxWait   string `mapstructure:"retry_max_wait"`  // 退避上限，默认 "2s"
    MaxIdleConns   int    `mapstructure:"max_idle_conns"`
    MaxIdlePerHost int    `mapstructure:"max_idle_conns_per_host"`
    SkipVerify     bool   `mapstructure:"skip_verify"`     // 跳过 TLS 校验（仅测试/联调）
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
skip_verify = false
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-26 | HTTP 客户端 | resty 底座 + 框架薄封装（默认超时/重试/日志/request-id/JSON）；不重写客户端 |

## 5. 任务

- T31 HTTP 客户端：resty 封装（默认超时/重试退避/JSON 便捷/request-id 传播/日志脱敏/连接池/TLS skip_verify）+ `R(ctx)` 逃逸口。
