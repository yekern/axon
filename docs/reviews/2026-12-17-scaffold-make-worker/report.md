# 脚手架可用性、make 扩展与异步 worker 验收快照（2026-12-17）

> 状态:已实现|日期:2026-12-17
> 关联代码:`scaffold/`、`cmd/make.go`
> 契约:[scaffold.md](../../architecture/scaffold.md)、[framework-overview.md](../../architecture/framework-overview.md)
> 取代:无|被取代:无

> 快照只读:记录本次模板可用性、make 新构件与 worker starter 的验收证据,不回写历史结论。

## 变更摘要

- **模板可用性(切片 A)**:生成完整注释版 `config.toml`(覆盖 queue/cron/storage/mail/sms/session/csrf/cors/ratelimit/tracing 等全段)与项目 `README.md`(quickstart、命令/make 表、注册约定、能力用法速查);starter 新增 `views/prefs.html` + `GET/POST /prefs`(session + 业务 cookie + CSRF 表单)与 `internal/requests.EchoRequest`;修正 `make middleware` 生成到 `app/middleware_<name>.go`(`package app`),优化 handler/migration 模板。
- **make 新构件(切片 B)**:新增 `make event/listener/notification/request/policy/job/task` 七类模板;event/request 支持 `--fields`;`event/listener/job/policy/task` 通过脚手架预置注册表 + `init` 自动接线;当前 make 共 16 类。
- **worker 与异步 starter(切片 C)**:生成 `app/console/worker.go` 命令,并发消费 `<app>-events` 事件桥、`notifications` 通知与 `internal/jobs` 注册的 job topics;支持 SIGINT/SIGTERM 优雅退出;starter 带 `internal/events`/`internal/listeners` 注册表与 `UserRegistered` 示例、`internal/jobs` 注册表与 `demo` job、`internal/policies`/`internal/tasks` 占位注册表,`app/providers.go` 自动装配。

## 验收命令与结果

| 验收项 | 命令 / 场景 | 结果 |
|---|---|---|
| 脚手架单测 | `go test ./scaffold` | 通过;覆盖生成文件、完整 config 段、README、prefs 表单、worker、16 类 make 关键输出与 middleware 新路径 |
| 全量 | `go build ./... && go vet ./... && go test ./...` | 通过 |
| 审查修复 | `go test ./scaffold`;`make request CreateUser --fields "when:time.Time"`;生成 `config.toml` + `AXON_APP_ENV=production` + `ApplyProductionLogPreset` | 通过;request 生成 `import "time"`;生产日志 preset 正确落到 `json/file` |
| 生成项目编译 | `axon new example.com/demo` → `go mod tidy` → `go build ./...` | 通过 |
| make 全量编译 | 在生成项目依次运行 `make event/listener/notification/request/policy/job/task/middleware/handler/service/provider/command/model/migration/factory/seeder` 后 `go mod tidy && go build ./...` | 通过 |
| 注册表/示例运行 | 生成项目临时测试 `events.Bind` + `listeners.Bind` 后 `Emit(UserRegistered/OrderPaid)`;`jobs.Snapshot()` 中 `demo`/`send_mail` 处理器执行;`tasks.Apply(cron)` | 通过 |
| 路由清单 | `go run . routes:list` | 输出 `GET /`、`GET /prefs`、`POST /prefs`、`GET /api/ping`、`POST /api/echo`、`GET /healthz`、`GET /readyz` |
| Web 表单流程 | `serve` 后 `GET /prefs` 带 cookie 渲染 `_csrf`,`POST /prefs` 提交 `theme=dark` | GET 200 含 64 位 CSRF token;POST 303 重定向 `/prefs`;再次 GET 显示 `dark` 且写入 `theme` cookie;`/` 英文 `Welcome` |
| API 示例 | `GET /api/ping?name=axon`;`POST /api/echo` 合法/缺字段 | ping 200 `hello, axon`;echo 200 回显;缺字段 422 `code=10001`,`data.message` 本地化 |
| Worker starter | 构建后启动 `worker`,2 秒后 SIGTERM | 日志 `worker started: jobs=[demo send_mail]`;退出码 0;无 panic |
| 文档 | `docs/architecture/scaffold.md`、`framework-overview.md`、`docs/project/tasks.md`(T9/T9b/T41) | 已同步并挂总索引 |

## 备注

- 新模板生成的 `internal/notifications` 为 `make notification` 的目标目录;`internal/policies`/`internal/tasks` 已预置占位/注册表文件以便自动接线。
- `worker` 使用 `[queue] concurrency` 作为消费者并发度;默认 `queue.driver=redis`(见生成 `config.toml`),运行前需 Redis 可用。
