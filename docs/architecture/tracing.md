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
func Init(cfg TracingConfig) (shutdown func(), error)  // TracerProvider + OTLP exporter
```

- **埋点**：gin 中间件（span 包裹请求）、gorm 插件（span 包裹 SQL）、httpclient transport（span + W3C `traceparent` 传播）、queue 发布/消费。
- **松耦合**：gorm/httpclient/queue 的埋点经可选 hook（`tracing.OnGorm(db)`/`OnHTTPClient(c)`/`OnQueue(q)`）在 Provider func 后调用，能力包不编译期依赖 tracing；`enabled=false` 时这些 hook 为 no-op。
- **与 logger 打通**：span 的 `trace_id` 写入日志字段（关联 [logger.md](logger.md) request-id）。
- **采样/禁用**：`sample_ratio`（prod 建议低采样）；`enabled=false` 时 no-op provider（零开销）。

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
