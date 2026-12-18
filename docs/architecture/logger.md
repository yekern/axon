# 日志统一封装（logger）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`logger/`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

**一个包、一个实例、一个出口**：业务代码、gorm、gin 三处日志全部汇入同一个 zap logger 与同一个日志文件，禁止散落的 `fmt.Println` / 裸 `zap` 实例。

## 2. 设计

统一入口（package `logger`，业务里 `log "github.com/yekern/axon/logger"` 别名导入）：

```go
// logger/logger.go
func Init(cfg config.LogConfig) error          // bootstrap 第 3 步调用，构建全局 logger
func L() *zap.Logger                           // 原始实例（供适配器取用）
func Debug(msg string, fields ...zap.Field)
func Info(msg string, fields ...zap.Field)
func Warn(msg string, fields ...zap.Field)
func Error(msg string, fields ...zap.Field)
func With(fields ...zap.Field) *zap.Logger     // 派生结构化字段
func Named(name string) *zap.Logger            // 按模块命名
func WithContext(ctx context.Context) *zap.Logger // 自动带 request-id/trace-id
func Sync()                                    // 退出前 flush（bootstrap defer）
```

三处使用者：

| 使用方 | 适配方式 |
|---|---|
| 业务代码 | 直接 `log.WithContext(ctx).Info("user created", zap.Int64("uid", id))` |
| gorm | `gormlogger.Interface` 适配器（`logger/gorm.go`），SQL/慢查询/错误转 zap |
| gin | 访问日志中间件 + `logger/ginadapter` 把 `gin.DefaultWriter`/`DefaultErrorWriter` 重定向到 zap |

**gorm 适配器**：实现 `gormlogger.Interface`，`Trace` 里按耗时决策——超过 `slow_sql` 阈值记 Warn（带 elapsed/rows/sql 字段），普通 SQL 按 `gorm_level` 记 Debug，错误记 Error。SQL 参数脱敏**默认开启**。

**gin 适配器(T91)**：`AccessLog()` 中间件记录 method/path/status/latency/req-id/client-ip；gin 默认 writer 重定向已移至独立子包 `logger/ginadapter`（`Redirect()`/`Install(l)`，bootstrap 显式安装），把 `gin.DefaultWriter`、`gin.DefaultErrorWriter` 路由到 zap 的 warn/error 级别，让 gin 内部的 panic 恢复、路由调试信息也进统一文件。核心 `logger` 包不再 import gin；旧的 `logger.RedirectGin()` 保留为弃用 shim，通过 ginadapter init 注册的 hook 委托（未链接 adapter 时为空操作）。

**多 Application 生命周期(T92)**:`logger.New(cfg)` 返回独立 `Instance` sink,bootstrap 为每个 Application 创建并安装兼容全局指针;`Install` 不 retire 其他活跃 Application 的 sink,`RemoveInstance` 在当前实例关闭时回退到最近存活的实例。请求中间件把 `app.Logger()` 注入 `context`, `logger.WithContext` 优先使用 `logger.LoggerFromContext(ctx)`;`app.Logger()` 是应用专属 sink,包级 `logger.L()` 仍是兼容回退。Gin adapter 仍按最近全局兼容 logger 输出。

**敏感信息脱敏（默认开启）**：

- gorm SQL 参数脱敏（含 `db.Scan` 的 Recorder 路径，通过 `gormlogger.RecorderParamsFilter` 保持占位符）、`Authorization`/`Cookie`/密码/手机号/token 等敏感字段按规则打码后才落日志；`Mask` 同时匹配带引号/表限定的列名（`users`.`password` = '...'）与 gorm 错误文本中的敏感值；
- `AccessLog` 不记录 `Authorization`、`Cookie` 头与请求体，query 中的 token 打码；
- SMS/Mail 的 `log` 驱动在生产环境（`app.env=production`）拒绝启动（见 [sms.md](sms.md)/[mail.md](mail.md)）。

**request-id 贯穿**：入口中间件生成 request-id 写入 `context.Context`（`WithRequestID`），`log.WithContext(ctx)` 自动带出；`AccessLog` 与 `Recovery`（见 [core-architecture.md](core-architecture.md)）共用同一 request-id，跨日志行关联一次请求。

**输出与轮转**：

```go
// logger/rotate.go —— lumberjack（大小/保留天数/备份）+ 午夜定时 Rotate（按日）
type RotateWriter struct {
    lj       *lumberjack.Logger
    daily    bool
    stop     chan struct{}
}
func newRotateWriter(f config.LogFileConfig) (io.Writer, func(), error)
```

- `MaxSize`(MB) 触发按大小分割；`MaxAge`/`MaxBackups` 控制保留；`Daily=true` 时按本地自然日轮转：午夜定时器和跨天首次写入都会调用幂等的 `lumberjack.Rotate()`，启动时若已有活动文件属于更早日期，首次写入前也会先归档并新建当前文件（覆盖进程跨午夜、重启、跨天停机等场景）。活动文件始终为配置的 `path`，旧文件归档成带时间戳备份（`compress=true` 时压缩）；两种轮转策略叠加，满足「按日记录 + 大小分割」。
- `Output=stdout|file|both`：dev 默认 stdout（console 格式），prod 默认 file（json 格式）。
- `Compress=true` 压缩历史备份。

## 3. 配置

```go
type LogConfig struct {
    Level     string         `mapstructure:"level"`      // debug|info|warn|error
    Format    string         `mapstructure:"format"`     // json|console
    Output    string         `mapstructure:"output"`     // stdout|file|both
    GormLevel string         `mapstructure:"gorm_level"` // gorm 日志级别
    SlowSQL   int            `mapstructure:"slow_sql"`   // 慢查询阈值(ms)
    File      LogFileConfig  `mapstructure:"file"`
}

type LogFileConfig struct {
    Path       string `mapstructure:"path"`        // ./storage/logs/app.log
    MaxSize    int    `mapstructure:"max_size"`    // MB，触发大小分割
    MaxAge     int    `mapstructure:"max_age"`     // 天，保留
    MaxBackups int    `mapstructure:"max_backups"` // 备份数
    Daily      bool   `mapstructure:"daily"`       // 按日分割
    LocalTime  bool   `mapstructure:"local_time"`  // 本地时区命名
    Compress   bool   `mapstructure:"compress"`    // 压缩历史备份
}
```

```toml
[log]
level = "info"
format = "json"
output = "file"
gorm_level = "warn"
slow_sql = 200

[log.file]
path = "./storage/logs/app.log"
max_size = 100
max_age = 30
max_backups = 30
daily = true
local_time = true
compress = true
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-8 | 日志 | 统一 `logger` 包：业务/gorm/gin 三处同出口，按日 + 按大小双策略轮转 |

## 5. 任务

- T2 配置 + 日志初始化（viper 加载、强类型 Config、日志桥）
- T12 统一日志：`logger` 包 + 旋转 writer（按日+按大小）+ gorm/gin 适配器，验收 `go test ./logger -run 'TestRotate|TestGormAdapter|TestGinAdapter'`
- T91 logger/gin 适配拆包与依赖图净化：gin writer 重定向移至 `logger/ginadapter`，bootstrap 显式安装，保留 `logger.RedirectGin` 弃用 shim；核心 logger/database 依赖图去除 gin 并增加依赖图回归测试。
- T92 多 Application logger 实例与 context 路由：独立 sink 安装/回退、关闭所有权隔离、请求 context logger 路由。
