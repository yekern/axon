# 稳定性、性能与安全加固审查快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联代码:`bootstrap/`、`database/repository.go`、`middleware/`、`cache/memory.go`、`cron/`、`queue/database.go`、`filesystem/`、`mail/mail.go`、`httpclient/client.go`、`event/`、`cookie/cookie.go`、`logger/gin.go`、`config/defaults.go`
> 契约:[framework-overview.md](../../architecture/framework-overview.md)、[middleware.md](../../architecture/middleware.md)、[database.md](../../architecture/database.md)、[queue.md](../../architecture/queue.md)
> 取代:无|被取代:无
> 前序快照:[2026-12-17-full-review/report.md](../2026-12-17-full-review/report.md)、[2026-12-17-full-review-followup/report.md](../2026-12-17-full-review-followup/report.md)(只读)

> 快照只读:本文件记录本轮稳定性/性能/安全加固的发现、修复与验收结果。

## 1. 本轮发现并修复的问题

### 1.1 安全

| 问题 | 修复 | 文件 |
|---|---|---|
| 静态文件 wrapper 仅做词法 `filepath.Rel` 校验,`public/` 内的符号链接可逃逸并读取根外文件 | 解析根目录真实路径,逐文件 `EvalSymlinks` 后再次校验仍在根内;根内符号链接正常服务,根外返回 next handler | `bootstrap/bootstrap.go` |
| `Repository.List` 的 `Where`/`Like` map 键直接拼入 SQL,`Order`/`Preload` 直接传给 GORM;请求可控排序/列名可注入 SQL | `List` 前置校验:列名限 `column`/`table.column`;`Order` 每项限标识符 + `ASC|DESC` + 可选 `NULLS FIRST/LAST`;`Preload` 限关联路径;非法值返回错误,高级表达式走 `repo.DB()` | `database/repository.go` |
| 邮件 `Subject`/地址/自定义 Header/附件文件名未拒绝 CR/LF,存在 SMTP 头注入面 | `validateMessage` 拒绝 CR/LF;自定义 Header 名按 RFC 字段名白名单校验 | `mail/mail.go` |
| 生产环境 S3 盘缺少静态凭据未被 `CheckProduction` 拦截(仅 oss/cos/obs/kodo 被检查) | 将 `s3` 纳入生产凭据校验;文档明确 S3 不退化 memory mock | `filesystem/helpers.go`、`docs/manual/storage.md` |
| `?lang=` 原样进入上下文,任意长/非法字符串会在每次翻译调用中被反复解析 | 语言中间件将 `?lang=` 规范化为合法 base tag 并拒绝 >64 字符;`Accept-Language` 解析上限 2048 字符 | `middleware/lang.go` |

### 1.2 稳定性

| 问题 | 修复 | 文件 |
|---|---|---|
| 数据库队列每个 worker 各自轮询,空闲时产生 `concurrency × (1/poll_interval)` 次查询,且并发度高时数据库负载线性放大 | 改为单个 poller + 信号量控制的 worker pool:空闲轮询与并发度无关;在途 claim 数受并发度约束;租约由 worker 启动续期 | `queue/database.go` |
| `cron.Stop()` 仅等待任务自然结束,不取消运行中 job 的 context;长任务拖住优雅关闭 | Scheduler 持有 base job context,`Stop()` 先取消再等待;`Start()` 支持重启并重建 context;续期 goroutine 在停止时等待退出 | `cron/scheduler.go` |
| 云存储 OSS/OBS/COS/Kodo 的 HTTP 客户端缺少连接/响应头超时(Kodo `Get` 直接用 `http.DefaultClient`),依赖故障可能无限阻塞 | 统一 `newCloudTransport`(dial 10s/TLS 10s/响应头 30s/空闲 90s,不设整体 Client.Timeout 以支持流式传输),接入四个驱动 | `filesystem/helpers.go`、`oss.go`、`obs.go`、`cos.go`、`kodo.go` |
| `/readyz` 内置探针使用 `context.Background()`,DB/Redis 卡住时请求无限挂起 | database/redis/queue 内置探针统一 2s 超时 | `bootstrap/bootstrap.go` |
| 数据库启动校验使用无超时 context;不可达 DB 可能长时间挂起启动 | `assemble` 启动校验加 10s 超时 | `bootstrap/bootstrap.go` |
| 重复路由/重复路由名直到 serve 调用 `Router.Handler()` 时才由 gin panic | `validateRoutes` 提前返回错误(重复 `method+path`、重复非空 route name) | `bootstrap/bootstrap.go` |
| 优雅关闭超时后未强制关闭在途连接,close hooks 可能在活连接处理中释放资源 | `srv.Shutdown` 超时后调用 `srv.Close()` | `bootstrap/serve.go` |
| `event` worker pool 未对任意异步 job 做兜底 recover;`Emit(nil)` 会 panic | worker pool 统一 recover 并记录堆栈;`Emit(nil)` 返回错误 | `event/workerpool.go`、`event/dispatcher.go` |
| Cookie `Delete` 未像 `Set` 一样校验最终 Cookie 属性 | `Delete` 增加 `ck.Valid()` 校验 | `cookie/cookie.go` |
| 配置 `server.port`/`server.max_body_bytes` 缺少边界校验 | `validateConfig` 拒绝越界值 | `bootstrap/bootstrap.go` |

### 1.3 性能

| 问题 | 修复 | 文件 |
|---|---|---|
| `memory` 缓存在大工作集下每 256 次写入扫描全表,且无过期项时也扫描 | 改为按时间间隔 sweep(默认 TTL/4,限制在 1s..1m),高写入下扫描频率固定 | `cache/memory.go` |
| `httpclient` 在 `retry=0` 时仍把 `io.Reader` body 整体 `io.ReadAll` 进内存 | 仅 `retry>0` 时首请求缓冲以支持重放;`retry=0` 保留流式上传 | `httpclient/client.go` |
| `AccessLog` 空 query 仍执行 3 次正则脱敏 | `logger.Mask` 空字符串快速返回 | `logger/gin.go` |

### 1.4 正确性

| 问题 | 修复 | 文件 |
|---|---|---|
| 默认 CORS `allowed_methods` 缺少 `PATCH`,与 Router.PATCH/Resource 更新路由不一致 | 默认值补充 `PATCH`,同步文档 | `config/defaults.go`、`docs/architecture/framework-overview.md`、`docs/manual/http.md` |

## 2. 新增/更新测试

- `bootstrap/serve_test.go:TestStaticHandlerRejectsSymlinkEscape`:根外目录/文件 symlink 被拒绝,根内 symlink 仍可服务。
- `bootstrap/followup_test.go:TestBootstrapRejectsDuplicateRoutes`:重复路由启动期报错。
- `database/regression_test.go:TestListRejectsUnsafeIdentifiers`:注入式 Where/Like/Order/Preload 被拒绝,合法排序/过滤通过。
- `mail/regression_test.go:TestValidateMessageRejectsHeaderInjection`:Subject/地址/Header/附件名 CR/LF 与非法 Header 名被拒绝。
- `cron/scheduler_test.go:TestStopCancelsJobContext`:Stop 取消协作式任务 context 且快速返回。
- `config/regression_test.go:TestCORSDefaultsIncludePatch`:默认 CORS 方法含 PATCH。
- `filesystem/regression_test.go:TestCheckProductionRequiresS3Credentials`、`TestCloudTransportHasTimeouts`:S3 生产凭据与云 transport 超时。
- `middleware/lang_test.go`:语言规范化、非法/超长输入回退默认语言。
- `event/regression_test.go:TestNilEventAndWorkerPoolPanicAreContained`:`EmitAsync(nil)` 上报 onError;worker panic 不击穿 pool。
- 既有回归测试全部保持通过;`queue` 数据库队列在 `-race -count=1` 下通过。

## 3. 验收结果

| 验收项 | 命令 | 结果 |
|---|---|---|
| 构建 | `go build ./...` | 通过 |
| 静态检查 | `go vet ./...` | 通过 |
| 全量单测 | `go test ./...` | 35 个包全部通过 |
| 全量竞态 | `go test -race ./...` | 35 个包全部通过 |
| 队列定向竞态 | `go test -race ./queue -count=1` | 通过 |
| 文档链接 | `docs/README.md` 新快照索引与相对链接 | 可达 |

## 4. 仍保留的边界

1. **chunked 超大请求体且 handler 不读取**:`http.MaxBytesReader` 限读;handler 读取超限映射 413;不主动整包缓冲,严格入口限制由反向代理完成。
2. **真实 broker/云厂商往返**:RabbitMQ/RocketMQ/NSQ 与云 mail/sms/storage 凭据未在本机做真实网络往返;由单测/契约/代码审查覆盖。
3. **`SetDatabase`/`SetRedis` 覆盖**:仅替换 app 字段与后续访问者;已构造的 cache/queue/限流器/WS bus 仍持有装配期实例(文档已明确需 Provider 重建或配置/Options)。
4. **`SendToUser` 仅按 UserID**:多租户/多 guard 同名 ID 需全局唯一;WebSocket 定向边界已文档化。
5. **产品能力边界**:worker 单进程消费(无 `--only`)、`make route/resource/controller` 单文件生成、默认 RBAC provider 为 nil、S3 不支持逐对象 ACL。
6. **`view.RenderWith` 按请求 clone 模板**:保证并发/嵌套渲染隔离,极端高吞吐 SSR 场景可再评估模板池化。
