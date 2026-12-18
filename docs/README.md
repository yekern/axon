# 文档索引

> 本仓为 Axon 框架库（module `github.com/yekern/axon`）。

## 新手入口

- [../README.md](../README.md) — 仓库总入口：项目介绍、安装、5 分钟快速开始、生成项目目录与配置速览
- [manual/getting-started.md](manual/getting-started.md) — 安装/构建 CLI、创建第一个项目、启动验证、常见排错
- [manual/project-structure.md](manual/project-structure.md) — 生成项目目录结构、启动/请求链路、ServiceProvider 与扩展位置
- [manual/configuration.md](manual/configuration.md) — 全局配置加载顺序、全部配置段与默认值、环境变量、生产安全校验与多实例清单
- [manual/README.md](manual/README.md) — 使用手册总索引（索引 1 篇 + 全局入门 3 篇 + 能力文档 29 篇，共 33 篇）
- [architecture/framework-overview.md](architecture/framework-overview.md) — 框架总览：目标/非目标/技术选型/配置总契约/决策索引
- [architecture/core-architecture.md](architecture/core-architecture.md) — 核心骨架：组合根 / 扁平装配 / bootstrap / Context 路由 / 权限 / 统一响应 / CLI
- [architecture/bootstrap.md](architecture/bootstrap.md) — Bootstrap 包拆分设计：职责边界 / 内部包 DAG / 迁移阶段与复杂度门禁
- [architecture/package-boundaries.md](architecture/package-boundaries.md) — 全仓包边界与代码体量治理设计：度量基线 / 目标布局 / T108-T122 迁移顺序
- [project/tasks.md](project/tasks.md) — 开发计划（T1–T158 已完成）
- [reviews/2026-12-17-framework-audit/report.md](reviews/2026-12-17-framework-audit/report.md) — 框架全量审查与修复快照（2026-12-17，只读）
- [reviews/2026-12-17-scaffold-routes/report.md](reviews/2026-12-17-scaffold-routes/report.md) — 脚手架路由包与 starter 示例验收快照（2026-12-17，只读）
- [reviews/2026-12-17-console-cookie/report.md](reviews/2026-12-17-console-cookie/report.md) — Console 自定义命令与 Cookie 包验收快照（2026-12-17，只读）
- [reviews/2026-12-17-scaffold-make-worker/report.md](reviews/2026-12-17-scaffold-make-worker/report.md) — 脚手架可用性、make 扩展与异步 worker 验收快照（2026-12-17，只读）
- [reviews/2026-12-17-capability-guide/report.md](reviews/2026-12-17-capability-guide/report.md) — 能力使用手册与模板示例包验收快照（2026-12-17，只读）
- [reviews/2026-12-17-capability-coverage/report.md](reviews/2026-12-17-capability-coverage/report.md) — 全能力覆盖分析与模板缺口补齐验收快照（2026-12-17，只读）
- [reviews/2026-12-17-full-review/report.md](reviews/2026-12-17-full-review/report.md) — 全能力逐项审查、整体链路复核与修复快照（2026-12-17，只读）
- [reviews/2026-12-17-full-review-followup/report.md](reviews/2026-12-17-full-review-followup/report.md) — 全量审查剩余问题与风险续修快照（2026-12-17，只读）
- [reviews/2026-12-17-hardening-review/report.md](reviews/2026-12-17-hardening-review/report.md) — 稳定性、性能与安全加固审查快照（2026-12-17，只读）
- [reviews/2026-12-17-cron-leader-lease-provider-split/report.md](reviews/2026-12-17-cron-leader-lease-provider-split/report.md) — 定时任务 leader 租约防重与模板 ServiceProvider 拆分快照（2026-12-17，只读）
- [reviews/2026-12-17-doc-command-verification/report.md](reviews/2026-12-17-doc-command-verification/report.md) — 文档命令示例验证与修正快照（2026-12-17，只读）
- [reviews/2026-12-17-manual-architecture-command-audit/report.md](reviews/2026-12-17-manual-architecture-command-audit/report.md) — 功能手册与架构文档命令示例复核快照（2026-12-17，只读）
- [reviews/2026-12-17-util-replace-lancet/report.md](reviews/2026-12-17-util-replace-lancet/report.md) — 自研通用工具包并移除 lancet 依赖快照（2026-12-17，只读）
- [reviews/2026-12-17-cursor-pagination/report.md](reviews/2026-12-17-cursor-pagination/report.md) — 完善分页(offset 加固 + 游标/keyset 分页)快照（2026-12-17，只读）
- [reviews/2026-12-17-api-docs-scalar/report.md](reviews/2026-12-17-api-docs-scalar/report.md) — API 文档(OpenAPI 3 + Scalar UI)实现快照（2026-12-17，只读）
- [reviews/2026-12-17-merged-config/report.md](reviews/2026-12-17-merged-config/report.md) — 类型化配置段与多文件合并重构快照（2026-12-17，只读）
- [reviews/2026-12-17-feature-slice-review/report.md](reviews/2026-12-17-feature-slice-review/report.md) — 按功能切片审查与整体链路审查快照（2026-12-17，只读）

## 验收与集成测试门禁
- 发布/收尾验收脚本：`scripts/verify-release.sh`（框架 `build/vet/test/-race` → `axon new` 生成项目 → `go mod tidy/build/test` → `migrate/seed` → 启动 `serve` 校验 `/healthz`、`/api/ping`、`/openapi.json` → SIGTERM 退出码 0 → 多实例集成测试入口）。
- 多实例集成测试：`go test ./integration -count=1 -v`。真实 Redis 相关用例需要设置 `AXON_TEST_REDIS_ADDR`;未设置或不可达时明确 `SKIP` 并输出原因。真实 broker(NSQ/RocketMQ/RabbitMQ)验证归属 T81,未配置 `AXON_TEST_NSQ_NSQD` / `AXON_TEST_ROCKETMQ_ENDPOINT` / `AXON_TEST_RABBITMQ_URL` 时同样明确跳过,不伪造通过。
- `scripts/verify-release.sh` 在未提供外部 Redis 时会启动临时 miniredis 仅用于生成项目 serve 冒烟,不会把它当作多实例集成测试通过;任何一步失败脚本非零退出并清理临时目录/子进程。

## 能力设计（architecture/）

| 能力 | 文档 |
|---|---|
| 脚手架生成器（`axon new` + `axon make`） | [scaffold.md](architecture/scaffold.md) |
| AI Agent 指南生成（`AGENTS.md` / Skill） | [agent-guide.md](architecture/agent-guide.md) |
| 通用工具（字符串/切片/时间/数字/参数转换） | [utils.md](architecture/utils.md) |
| API 文档（OpenAPI 3 + Scalar UI） | [api-docs.md](architecture/api-docs.md) |
| 配置系统（类型化配置段 + 多文件 TOML 合并 + 运行时覆盖） | [config-system.md](architecture/config-system.md) |
| 鉴权与权限（JWT/RBAC） | [auth.md](architecture/auth.md) |
| 全局中间件（CORS/限流/健康检查/装配顺序） | [middleware.md](architecture/middleware.md) |
| 数据访问（gorm 二次封装/redis/迁移） | [database.md](architecture/database.md) |
| 工厂与数据填充（factory/faker/seeder） | [factory.md](architecture/factory.md) |
| 缓存（cache 抽象 + 多后端） | [cache.md](architecture/cache.md) |
| HTTP 客户端（resty 封装） | [httpclient.md](architecture/httpclient.md) |
| 测试（testutil） | [testing.md](architecture/testing.md) |
| 视图渲染（html/template） | [view.md](architecture/view.md) |
| Vite 资产管线（可选） | [vite.md](architecture/vite.md) |
| 分布式锁 | [lock.md](architecture/lock.md) |
| 通知（多通道） | [notification.md](architecture/notification.md) |
| 追踪（OTel） | [tracing.md](architecture/tracing.md) |
| 日志（gorm/gin 适配 + 轮转） | [logger.md](architecture/logger.md) |
| 文件存储（6 驱动） | [storage.md](architecture/storage.md) |
| 消息队列（redis/database/sync/RocketMQ/RabbitMQ/NSQ） | [queue.md](architecture/queue.md) |
| 事件系统 | [event.md](architecture/event.md) |
| 加解密（应用密钥） | [crypt.md](architecture/crypt.md) |
| 本地化 | [i18n.md](architecture/i18n.md) |
| 表单验证 | [validate.md](architecture/validate.md) |
| 验证码（image + behavior） | [captcha.md](architecture/captcha.md) |
| 短信 | [sms.md](architecture/sms.md) |
| 邮件 | [mail.md](architecture/mail.md) |
| 会话 + CSRF | [session.md](architecture/session.md) |
| Cookie（业务 cookie，签名/加密） | [cookie.md](architecture/cookie.md) |
| 定时任务 | [cron.md](architecture/cron.md) |
| WebSocket | [websocket.md](architecture/websocket.md) |

## 我要写 X 放哪

| 内容 | 位置 |
|---|---|
| 框架/能力设计 | `docs/architecture/`（一个能力一份文档，含需求+设计+验收） |
| 贯穿性架构（组合根/扁平装配/路由） | `docs/architecture/core-architecture.md` |
| 开发计划/任务账本 | `docs/project/tasks.md` |
| 决策记录 | 随能力文档的「决策」节；贯穿性决策见 overview |
| 强制规范 | `docs/specs/` |
| 教程/使用手册 | `docs/manual/`(索引 1 篇 + 全局入门:getting-started/project-structure/configuration 3 篇 + 能力文档 29 篇，共 33 篇) |
| 验收/评审快照 | `docs/reviews/` |
| 被取代/归档 | `docs/archive/` |
