# 追踪（tracing，OpenTelemetry）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`tracing/`
> 契约：[framework-overview.md](framework-overview.md) §6（`TracingConfig`）
> 取代：无｜被取代：无

## 1. 需求

分布式链路追踪（gin / gorm / httpclient / queue 埋点），与 [logger.md](logger.md) 的 request-id 打通，定位慢请求与跨服务调用。

## 2. 设计

选型 OpenTelemetry（`go.opentelemetry.io/otel` + OTLP exporter）。

```go
// tracing/tracing.go
func Init(cfg config.TracingConfig) (shutdown func(), error) // TracerProvider + OTLP gRPC exporter
func Enabled() bool
func Tracer() trace.Tracer
func Propagator() propagation.TextMapPropagator

// opt-in hooks (no-op when enabled=false)
func OnGorm(db *gorm.DB)
func OnHTTPClient(c *http.Client)
func OnQueue(q queue.Queue) queue.Queue
```

- **埋点**：gin 中间件 `middleware.Tracing()`（`enabled=true` 时注册在 `request-id` 之后，span 包裹请求并提取/传播 W3C `traceparent`）、gorm 插件（替换 SQL 回调，defer 结束 span 且 panic 安全）、httpclient transport `OnHTTPClient(*http.Client)`（span + W3C `traceparent`/`X-Request-ID` 注入）、queue `OnQueue(queue.Queue) queue.Queue`（发布/消费 span + header 传播 + request-id 恢复）。
- **松耦合**：gorm/httpclient/queue 的埋点经可选 hook（`tracing.OnGorm(db)`/`OnHTTPClient(c)`/`OnQueue(q)`）在 Provider func 后调用（`OnQueue` 返回包装后的 Queue，bootstrap 在 event/notification 消费前包装内置队列），能力包不编译期依赖 tracing；`enabled=false` 时这些 hook 为 no-op。
- **与 logger 打通**：span 的 `trace_id` 写入日志字段（关联 [logger.md](logger.md) request-id）。
- **采样/禁用**：`sample_ratio`（prod 建议低采样）；`enabled=false` 时 no-op provider（零开销）。
- **多 Application 隔离(T92)**:`tracing.New(cfg)` 构建独立 `Instance` provider;bootstrap 安装/移除实例时保留其他存活应用 provider,`RemoveInstance` 回退到最近存活实例。请求中间件把实例 provider 通过 `tracing.WithProvider` 注入 context,`middleware.Tracing` 使用 `tracing.TracerFromContext(ctx)`;gorm/queue/httpclient 埋点在装配时捕获实例 tracer,避免全局 provider 切换串扰;包级 `tracing.Tracer()`/`Enabled()` 保留兼容语义。

## 3. 配置

```go
type TracingConfig struct {
    Enabled     bool    `mapstructure:"enabled"`
    Endpoint    string  `mapstructure:"endpoint"`     // OTLP 接收端
    ServiceName string  `mapstructure:"service_name"` // 默认 app.name
    SampleRatio float64 `mapstructure:"sample_ratio"` // 0~1
}
```

```toml
[tracing]
enabled = false
endpoint = "localhost:4317"
service_name = ""
sample_ratio = 0.1
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-34 | 追踪 | OpenTelemetry OTLP，埋 gin/gorm/httpclient/queue，与 request-id 打通 |

## 5. 任务

- T39 tracing：`Init` + 四埋点 + request-id 打通 + 采样/禁用（no-op）。
- T92 多 Application tracing 实例：独立 provider、context 注入、关闭回退与所有权隔离。
