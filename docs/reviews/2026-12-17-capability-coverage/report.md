# 能力覆盖分析、模板缺口补齐与验收快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联代码:`scaffold/`、`cmd/make.go`、`docs/manual/`、`docs/architecture/scaffold.md`
> 契约:[scaffold.md](../../architecture/scaffold.md)、[manual/README.md](../../manual/README.md)
> 取代:无|被取代:无

> 快照只读:记录本轮"全能力盘点 -> 缺口补齐 -> 验收"的证据,不回写历史结论。

## 1. 分析范围与结论

盘点框架全部能力包、`docs/architecture/*.md`、`docs/manual/**`(28 篇)、`scaffold/templates/**`、`scaffold/make.go` 与生成项目 `examples/**`。结论:

- 框架能力均有设计契约与使用手册;主要缺口集中在**生成模板没有可运行示例**:
  1. 鉴权只有 examples 级辅助函数,生成项目无受保护路由与 token 签发命令;
  2. 数据库只有空目录,没有可运行 model/迁移/仓储/工厂/填充链路;
  3. WebSocket 只有编译级 examples,无 starter 路由;
  4. `examples/` 缺 database、mail/sms 直发、i18n;
  5. `make` 缺 repository 与 handler test 生成器;
  6. 手册中存在几处与代码不一致的描述(sms `TemplateID`、crypt previous key env、i18n MsgID、testutil 选项/TestDB、seeder DB 注入)。
- 本轮已补齐上述模板/示例/make 缺口,并修正手册描述;其余属于框架运行时边界或需真实外部环境的项列在第 4 节。

## 2. 能力覆盖矩阵

| 能力 | 使用手册 | 生成项目模板/示例 | make | 结论 |
|---|---|---|---|---|
| 组合根/配置/启动 | `bootstrap-config.md` | `main.go`、`app/providers.go`、`config.toml`、`README.md` | - | 已覆盖 |
| HTTP/路由/响应/中间件 | `http.md` | `app/routes/{routes,web,api,ws}.go`、`internal/handlers/{home,ping,auth}.go` | `handler`、`test` | 已覆盖;`make test` 为本轮新增 |
| 鉴权权限(JWT/RBAC/Policy) | `auth.md` | `/api/me`(`.Auth()`)、`token:issue`、`examples/auth.go`、`internal/policies/` | `policy` | 本轮补齐;RBAC provider 仍需业务注入(安全默认拒绝) |
| Session/CSRF/Cookie | `session.md`、`csrf.md`、`cookie.md` | `/prefs` 表单、`views/prefs.html`、`internal/handlers/home.go` | - | 已覆盖 |
| 缓存/Redis/锁 | `cache-redis-lock.md` | `examples/cache.go`、`[cache]/[redis]` 配置 | - | 已覆盖 |
| 队列/Job/Worker | `queue.md`、`worker.md` | `app/console/worker.go`、`internal/jobs/{registry,demo}.go`、`examples/queue_event.go` | `job` | 已覆盖;starter job `demo` |
| 事件/监听器 | `event.md` | `internal/events/user_registered.go`、`internal/listeners/user_registered.go`、`examples/queue_event.go` | `event`、`listener` | 已覆盖 |
| 多通道通知 | `notification.md` | `internal/notifications/welcome.go`、`examples/notification.go` | `notification` | 已覆盖 |
| 邮件 / 短信 | `mail.md`、`sms.md` | `examples/mail_sms.go`、`examples/notification.go`、`[mail]/[sms]` 配置 | - | 本轮补齐直发示例;本地默认 log 驱动 |
| 数据库/迁移/仓储 | `database.md` | `internal/models/post.go`、`internal/repositories/post.go`、`migrations/00001_create_posts.sql`、`examples/database.go` | `model`、`repository`、`migration` | 本轮补齐;`make repository` 新增 |
| 工厂与填充 | `factory-seed.md` | `database/factories/post.go`、`database/seeders/post.go`、`app/providers.go` 的 `databaseProvider` | `factory`、`seeder` | 本轮补齐 starter 链路 |
| 文件存储 | `storage.md` | `examples/storage_http.go`、`[storage]` 配置 | - | 已覆盖 |
| HTTP 客户端 | `httpclient.md` | `examples/storage_http.go`、`[http_client]` 配置 | - | 已覆盖 |
| 验证码 | `captcha.md` | `examples/captcha_ws.go`、`[captcha]` 配置 | - | 已覆盖 |
| WebSocket | `websocket.md` | `app/routes/ws.go`(受保护 `/ws`)、`examples/captcha_ws.go` | - | 本轮补齐 starter 路由 |
| 定时任务 | `cron.md` | `internal/tasks/registry.go`、`examples/cron.go`、`[cron]` 配置 | `task` | 已覆盖 |
| 加解密 | `crypt.md` | `examples/crypto.go`、`[app] key`、`crypt.Encrypted` 示例 | - | 已覆盖;本轮修正轮换/哈希文档 |
| 验证/i18n/视图/Vite | `validate.md`、`i18n.md`、`view-vite.md` | `examples/{validation,i18n}.go`、`views/{home,prefs}.html`、`locales/`、`[view]/[vite]` 配置 | `request` | 已覆盖;本轮修正 i18n MsgID 文档 |
| 日志/追踪 | `logger-tracing.md` | `[log]/[tracing]` 配置、AccessLog/Tracing 中间件自动装配 | - | 已覆盖 |
| 测试 | `testing.md` | `make test` 生成 `testutil` handler 测试 | `test` | 本轮补齐;`testutil` API 文档已校正 |
| CLI/Console/脚手架 | `cli-scaffold.md` | `app/console/{hello,token,worker}.go`、`examples/`、README | 共 18 类 | 本轮补齐 token 与 repository/test |

## 3. 本轮发现并修复的问题

1. **鉴权模板缺口**:新增 `GET /api/me`(`internal/handlers/auth.go`,`.Auth()`)、`token:issue <user-id> [--tenant] [--roles]` 命令(default guard,production 无 `--force` 拒绝),并在生成 README/手册 `auth.md` 写明本地验证流程。
2. **数据库模板缺口**:新增 starter `Post` 模型、`PostRepository`、`00001_create_posts.sql`(适配框架 `SingularTable: true` 的 `post` 表名)、`posts` 工厂与 `PostSeeder`;`app/providers.go` 增加 `databaseProvider` 注入 `seeders.DB = app.DB()`;新增 `examples/database.go`。
3. **WebSocket 模板缺口**:新增 `app/routes/ws.go` 的受保护 `/ws` 路由(`.Auth()`,发送 welcome JSON),README/手册给出浏览器 `["Bearer", token]` 子协议示例。
4. **示例包补齐**:新增 `examples/database.go`、`examples/mail_sms.go`(Mailer/SMS 直发)、`examples/i18n.go`;README 示例表同步。
5. **make 扩展至 18 类**:新增 `make repository <Name>`(生成 `internal/repositories/<name>.go`,要求先生成 model)与 `make test <Name>`(生成 `internal/handlers/<name>_test.go`,基于 `testutil.NewApp`);`makeData` 增加 `Module`,`kindSpec` 增加 `suffix`。
6. **手册与代码对齐**:修正 `sms.SendRequest.TemplateID`、`AXON_APP_PREVIOUS_KEY` 环境变量轮换、argon2id PHC 哈希格式、`c.T(err.MsgID)` 直接查键、`testutil.WithConfig/WithMiddleware/WithAuthFactory/WithAuth` 与 `TestDB(t, WithModels/WithMigrations/WithConnection)`、seeder starter DB 注入说明等。
7. **生成 README 更新**:quickstart 增加 `migrate && seed`;命令表增加 `token:issue`;路由/示例/目录结构与 make 表加入 repository/test、database/mail_sms/i18n 和 `/api/me`、`/ws`。

## 4. 待后续优化/已知边界(本轮未改)

- **user 维度限流**:`[ratelimit] key_by=user|ip+user` 在鉴权失败路径不进入 postAuth 限流器(既有审计已知问题);需设计认证失败时的 IP 兜底计数。
- **WebSocket 入站消息**:`websocket.Connection` 当前读泵丢弃客户端入站帧,仅支持服务端推送;如需双向协议需扩展 Connection 的消息回调。
- **Worker 进程模型**:生成项目 `worker` 单进程消费 events/notifications/全部 job topics;尚无 `--only` 拆分或独立队列 worker 抽象。
- **make route/resource/controller**:路由生成无法自动修改 `routes.Register`,仍遵循"单文件生成"约束;复杂资源脚手架需另行设计。
- **RBAC provider**:默认 provider 为 nil(全部拒绝),生成项目不内置业务权限数据源;需在业务中通过 `bootstrap.Options.Authorizer`/Provider 注入。
- **队列/通知边界**:NSQ/RocketMQ 重投时通知去重头不保留;Redis 延迟泵 ZREM→XADD 存在极小崩溃窗口;真实 RabbitMQ/RocketMQ/NSQ 实例未做真连往返;`httpclient.R(ctx)` 逃逸口整体超时由调用方控制(保持调用方 ctx 身份)。
- **外部驱动**:mail/sms/对象存储云厂商驱动本地仅 log/mock 验证,生产需真实凭据。

## 5. 验收命令与结果

| 验收项 | 命令 / 场景 | 结果 |
|---|---|---|
| 脚手架单测 | `go test ./scaffold` | 通过(覆盖 starter 文件、路由、auth/db/token 内容、examples、make repository/test) |
| 全量 | `go build ./... && go vet ./... && go test ./...` | 通过 |
| 生成项目初始编译 | `/tmp/axonbin new example.com/demo` + replace + `go mod tidy && go build ./...` | 通过 |
| 数据库 starter | `go run . migrate && go run . seed`;临时测试查询 `post` 行数、调用 `examples.CreatePostDemo` | 通过;seed 后 `count >= 2`,Repository 写入返回非 0 ID |
| 示例运行 | 临时测试调用 `SendMailDemo`、`SendSMSDemo`、`TranslateDemo(app,"en")` | 通过(log 驱动输出;翻译返回 `Welcome`) |
| 全量 make | 依次生成 model/repository/handler/test/service/request/provider/command/middleware/event/listener/job/notification/policy/task/migration/factory/seeder 后 `go mod tidy && go build ./... && go test ./...` | 18 类全部通过;生成的 `Backup` handler 测试通过 |
| Auth 流程 | `token:issue u1 --roles admin`;`GET /api/me` 无 token/带 Bearer | 无 token 401,带 token 200 且返回 `UserID=u1`;token 输出到 stdout 可供命令替换 |
| 路由清单 | `routes:list` | 含 `/`、`/prefs`、`/api/ping`、`/api/me`、`/api/echo`、`/ws`、`/healthz`、`/readyz` |
| Worker | 启动 `worker` 后 SIGTERM | 日志 `worker started: jobs=[demo send_mail]`,退出码 0 |
| 手册/索引 | `docs/manual/` 28 篇 + 索引与链接检查 | 旧单文件已移除;索引覆盖全部 27 篇能力文档,相对链接可达(代码块内示例除外) |

## 6. 备注

- 设计契约以 `docs/architecture/*.md` 为准;使用手册位于 `docs/manual/README.md` 索引。
- 生成项目 starter 示例仅依赖本地可用能力(Redis 不可用时先启动 `[redis]` 或改用可运行配置);生产环境配置需替换密钥与驱动。
- `make repository`/`make test` 的依赖前置(先 model / 先 handler)已在生成 README 与手册说明。
