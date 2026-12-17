# 能力使用手册(按能力拆分)与模板示例包验收快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联代码:`docs/manual/`、`scaffold/templates/examples/`、`scaffold/templates/internal/notifications/`、`scaffold/templates/README.md.tmpl`
> 契约:[manual/README.md](../../manual/README.md)、[scaffold.md](../../architecture/scaffold.md)
> 取代:无|被取代:无

> 快照只读:记录能力使用手册拆分与生成项目示例包的验收证据,不回写历史结论。

## 变更摘要

- **能力使用手册(按能力拆分)**:
  - 原单文件 `docs/manual/capability-guide.md` 拆分为 `docs/manual/` 下 28 篇文档:索引 `README.md` + 27 篇能力文档,覆盖:
    - 基础:`bootstrap-config.md`、`http.md`
    - 安全与 Web:`auth.md`、`session.md`、`csrf.md`、`cookie.md`
    - 数据与缓存:`cache-redis-lock.md`、`database.md`、`factory-seed.md`
    - 异步:`queue.md`、`event.md`、`worker.md`、`notification.md`、`mail.md`、`sms.md`
    - 其他能力:`storage.md`、`httpclient.md`、`captcha.md`、`websocket.md`、`cron.md`、`crypt.md`、`validate.md`、`i18n.md`、`view-vite.md`、`logger-tracing.md`、`testing.md`
    - 工程化:`cli-scaffold.md`
  - 每篇含:配置片段/键说明、接入与使用步骤、可复制示例代码、生成项目对应文件、注意事项、架构契约链接。
  - `docs/manual/README.md` 提供完整文档索引表(能力 → 使用文档 → 架构契约)和共同基础(Application/Context 入口、启动命令、配置总则、示例文件对照);并挂到 `docs/README.md` 总入口。
- **生成项目示例包**:
  - 新增可编译的 `examples/` 包模板:`auth.go`、`cache.go`、`crypto.go`、`notification.go`、`queue_event.go`、`cron.go`、`storage_http.go`、`captcha_ws.go`、`validation.go`,全部随生成项目 `go build ./...` 编译校验。
  - 新增 starter `internal/notifications/welcome.go`(`Welcome` 实现 `notification.Notification`,默认 mail 通道)。
  - `README.md` 增加目录说明与 `examples/` 文件对照表,并指向 `docs/manual/README.md`。
- **文档/任务**:更新 `scaffold.md`、`framework-overview.md`、`docs/project/tasks.md`(T42 改为按能力拆分)、`docs/README.md`(入口与 T1–T42)。

## 验收命令与结果

| 验收项 | 命令 / 场景 | 结果 |
|---|---|---|
| 手册文件拆分 | 检查 `docs/manual/` 文件数与索引表 | 28 个 Markdown 文件;无单文件 `capability-guide.md`;索引表链接全部存在 |
| 文档可达性 | `docs/README.md` → `docs/manual/README.md` → 各能力文档 → 架构文档 | 全部相对链接可达;索引与架构文档无残留旧单文件链接 |
| 脚手架单测 | `go test ./scaffold` | 通过;断言 `examples/*.go` 与 `internal/notifications/welcome.go` 生成并含关键示例 API |
| 全量 | `go build ./... && go vet ./... && go test ./...` | 通过 |
| 生成项目编译 | `/tmp/axonbin new example.com/demo` → 加本地 replace → `go mod tidy` → `go build ./...` | 通过;生成 `examples/{auth,cache,crypto,notification,queue_event,cron,storage_http,captcha_ws,validation}.go` 与 `internal/notifications/welcome.go` |
| 示例运行 | 生成项目临时测试 boot 真实 app,依次调用 `IssueToken`、`CryptDemo`、`CacheDemo`、`StorageDemo`、`NotifyDemo`、`EventDemo`、`CronDemo`、`CaptchaDemo` | 通过(mail log 输出 `Hello from demo`;无 panic) |
| 示例渲染 | 生成项目 `README.md` | 含目录说明、`examples/` 文件对照表及 `docs/manual/README.md` 引用 |

## 备注

- 框架设计契约仍以 `docs/architecture/*.md` 为准,`docs/manual/` 只负责按能力提供配置、用法与示例说明,不重复维护状态表与契约细节。
- `examples/` 为函数级示例包,不被 `main`/Provider 引用;需要时复制到 `internal/services`/handler 中调用。
- 原快照中单文件手册的验收结果已被本次拆分替代;后续能力新增/变更请同步对应 `docs/manual/<capability>.md` 与 `docs/manual/README.md` 索引。
