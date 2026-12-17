# 日志(logger)与追踪(tracing)

> 状态:已确认|日期:2026-12-17
> 关联代码:`logger/`、`tracing/`、`config/log.go`、`middleware/accesslog.go`、`middleware/tracing.go`
> 契约:[logger.md](../architecture/logger.md)、[tracing.md](../architecture/tracing.md)
> 取代:无|被取代:无

## 1. 日志配置

```toml
[log]
level = "info"              # debug | info | warn | error
# format = "console"        # 留空跟随环境 preset:local/dev=console, production=json
# output = "stdout"         # 留空跟随 preset:local/dev=stdout, production=file
gorm_level = "warn"         # gorm 日志级别(连接级 log_level 可覆盖)
slow_sql = 200              # 慢查询阈值(ms)
[log.file]
path = "./storage/logs/app.log"
max_size = 100              # MB
max_age = 30                # 天
max_backups = 30
daily = true
local_time = true
compress = false
```

- **不要显式写 `format`/`output`** 如果要保留环境 preset 自动切换;显式设置会被视为强制覆盖。
- 日志统一出口:业务 `logger.Info/Warn/Error`、`app.Logger()`、gorm SQL、gin AccessLog 全部经同一 zap core;AccessLog 由固定中间件写入。
- 敏感脱敏默认开启:SQL 参数过滤(`gorm.ParamsFilter`/Recorder 路径)、SQL 文本带引号列名脱敏、错误文本、query 中 token/password/手机号等 `Mask`。
- **gin 适配器独立子包(T91)**:核心 `logger` 包只依赖 zap/config/gorm 日志接口,不导入 gin;gin 的 `DefaultWriter`/`DefaultErrorWriter` 重定向由 `github.com/yekern/axon/logger/ginadapter` 提供(`ginadapter.Redirect()`/`Install(logger)`,bootstrap 启动时自动安装)。旧的 `logger.RedirectGin()` 保留为弃用 shim,通过 adapter 注册 hook 委托;未链接 ginadapter 时该 shim 无操作。`go list -deps ./logger` 与 `go list -deps ./database` 均不再包含 `gin-gonic/gin`。
- 轮转:lumberjack 按大小 + 可选按日(`daily`)切割;`logger.Sync()` 会 flush 并关闭文件,进程退出由 bootstrap 自动调用。
- **多 Application 隔离(T92)**:每个 `bootstrap` 使用独立 `logger.Instance` 和文件/ stdout sink;`app.Logger()` 是应用专属 logger,框架请求中间件通过 `logger.WithLogger` 将其绑定到 request context,`logger.WithContext(ctx)` 优先读取 context logger。`logger.L()`/包级 `logger.Info` 保留为最近安装的兼容全局指针;关闭当前应用会回退到仍存活的最近 Application,不会关闭其他应用 sink。

## 2. 业务打日志

```go
import (
    "github.com/yekern/axon/logger"
    "go.uber.org/zap"
)

logger.Info("order created", zap.Uint64("order_id", id))
logger.WithContext(ctx).Info("request handled", zap.String("user_id", uid))

// 直接使用 app 注入的 logger
app.Logger().Warn("cache miss", zap.String("key", key))
```

- `logger.WithContext(ctx)` 自动附加 `request_id`(以及 tracing enable 时的 trace/span 信息);HTTP handler 中直接用 `logger.WithContext(c.Request.Context())` 或在框架自动日志里已携带。
- 不要在 `logger` 普通字符串消息里拼接密钥/明文密码;`Mask` 只作用于已知模式(gorm/query/敏感 key)。

## 3. 追踪(tracing)

```toml
[tracing]
enabled = false
endpoint = "localhost:4317"     # OTLP gRPC
service_name = ""               # 空 = app.name
sample_ratio = 0.1
```

- 启用后 bootstrap 初始化 OTLP tracer provider;固定中间件链插入 `Tracing` gin 中间件(提取/注入 W3C traceparent),并自动给 gorm、httpclient、queue 加埋点(对 Provider 后创建/覆盖的 gorm/queue/httpclient 也会补埋点)。
- 请求内 trace_id 通过 logger context 关联日志;`/healthz` 等 Raw 路由不经过追踪中间件。
- 关闭/替换 provider 会安全 shutdown 旧 provider,不覆盖并发初始化的新 provider;进程退出自动关闭 tracing。
- 业务自定义 span 可使用 `tracing.Tracer().Start(ctx, "name")`(或标准 `otel.Tracer`),复用 `ctx` 传播上下文。

## 4. 示例与验证

- 生成项目:`config.toml` 已带 `[log]`、`[log.file]`、`[tracing]` 段;`examples` 不单独演示日志(所有 handler 可 `app.Logger()`);AccessLog 在每个请求输出 `request_id/method/path/status/latency/client_ip`。
- 验证:
  ```bash
  go run . serve
  # 控制台日志包含 access { request_id... }
  # 设置 [tracing] enabled=true 并运行 collector 后,响应/日志带 trace 关联
  ```
- 测试:`go test ./logger ./tracing ./middleware` 覆盖脱敏、轮转、request-id/context、gin/gorm/queue 埋点、并发 init/shutdown。

## 5. 注意

- production 日志默认 JSON→文件;如显式保留 console 会失去集中采集/轮转,确保是有意配置。
- 慢 SQL/参数日志可能包含业务数据,确认脱敏规则覆盖你的敏感字段名(可扩展 logger Mask 或避免记录该字段)。
- 追踪 endpoint 不可达时不要阻塞启动(按 tracing 文档初始化语义);生产设置合理 `sample_ratio` 控制成本。
