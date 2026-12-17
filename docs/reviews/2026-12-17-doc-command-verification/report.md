# 文档命令示例验证与修正快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联代码:`bootstrap/keygen.go`、`queue/redis.go`、`scaffold/templates/README.md.tmpl`、`scaffold/templates/database/seeders/post.go.tmpl`、`README.md`、`docs/manual/*.md`
> 契约:[getting-started.md](../../manual/getting-started.md)、[project-structure.md](../../manual/project-structure.md)、[configuration.md](../../manual/configuration.md)、[cli-scaffold.md](../../manual/cli-scaffold.md)
> 取代:无|被取代:无

## 1. 实际执行验证

在临时目录用构建的 CLI 生成项目(`axon new example.com/...`,本地 `replace` + `go mod tidy`),执行文档中的命令:

| 类别 | 命令 | 结果 |
|---|---|---|
| CLI 构建/帮助 | `go build -o axon ./cmd`、`axon --help`、`axon new`(无参数) | 通过 |
| 生成项目构建 | `go mod tidy && go build ./...` | 通过 |
| 迁移 | `go run . migrate`、`go run . migrate:status`、`go run . migrate:rollback`、`go run . migrate:fresh` | 通过 |
| 填充 | `go run . seed`、`go run . seed --only posts` | 通过 |
| 命令/路由 | `go run . routes:list`、`go run . hello World`、`go run . --help` | 通过 |
| 密钥 | `go run . key:generate`(stdout 2 行;错误 Redis/无效 key 环境仍可独立运行) | 通过 |
| Token | `go run . token:issue u1 --roles admin` + `curl /api/me` | 无 token 401;带 token 200 |
| 服务 | `serve` 后 `curl /healthz`(200)、`/readyz`(200)、`/api/ping?name=axon`(200)、`/`(200)、`/robots.txt`(200)、SIGTERM 退出 0 | 通过 |
| CSRF/i18n/校验 | `/prefs` CSRF GET + POST(303;缺 token 403);`Accept-Language: en` 返回 Welcome、默认返回欢迎;`POST /api/echo` `{}`→422、`{"message":"hi"}`→200 | 通过 |
| Worker | `worker` 启动日志含 `worker started: jobs=[demo send_mail]`,SIGTERM 退出 0,空闲不再刷 `xreadgroup failed` 告警 | 通过 |
| 生成器 18 类 | 新项目依次执行 `model/repository/handler/test/service/request/provider/command/middleware/event/listener/notification/policy/job/task/migration/factory/seeder` 示例命令(非 starter 冲突名)后 `go build ./...`、`go test ./...` | 通过 |

## 2. 根据验证修正的文档

- 生成项目 starter 自带 `Post` 模型/迁移/仓储/工厂/seeder 与 `UserRegistered` 事件;把根 README、getting-started、database、factory-seed 中会撞名报错的 `make` 示例改为 `Article`/`ArticlePublished`/`Article` 等新名字,并注明覆盖保护。
- `docs/manual/queue.md`:错误的 `go run /path/to/axon make job SendMail` 改为 `axon make job SendMail`。
- `docs/manual/project-structure.md`:不存在的 `SetWebhook` 改为真实 setter(`SetNotifier/SetWebSocket/SetCaptcha...`)。
- `docs/manual/configuration.md`:删除不存在的 `database.connections.*.conn_max_idle_time`,更新 `conn_max_lifetime` 单位说明。
- `docs/manual/cli-scaffold.md`:补充 CLI 在 `PATH`/Redis 前提;本地开发 `replace` 注释;长驻 `serve`/`worker` 标注为单独终端运行,避免示例顺序执行卡住。
- `docs/manual/factory-seed.md`:`seed --only posts,users` 改为可运行的 `--only posts`(多 seeder 逗号用法在注释说明)。
- `docs/manual/getting-started.md`:修正 `key:generate` 只打印到 stdout、不会写文件的说明;本地 `replace` 放在 `go mod tidy` 之前。
- `scaffold/templates/README.md.tmpl`:快速开始补充 Redis/replace 说明;`key:generate` 输出说明修正;`make notification Welcome` 与 starter `welcome.go` 冲突改为 `OrderPaid`。
- `scaffold/templates/database/seeders/post.go.tmpl`:注释从旧 `databaseProvider` 更新为 `AppServiceProvider`。

## 3. 顺带修复的实现问题

- `bootstrap/keygen.go`:`key:generate` 原先用 Cobra `cmd.Printf`,默认输出到 **stderr**,导致文档 `go run . key:generate > .env` 得到空文件;改为 `fmt.Fprintf(cmd.OutOrStdout(), ...)`,输出到 stdout。
- `queue/redis.go`:空闲阻塞超时返回 `redis.Nil` 被当作错误每秒告警;改为静默 `continue`,worker 空闲/退出日志不再刷 `xreadgroup failed`。

## 4. 最终验证

- `go build ./...` 通过
- `go vet ./...` 通过
- `go test ./...` 35 个包全部通过
- `go test -race ./...` 35 个包全部通过
- 文档链接检查(不含评审快照)全部通过
- 临时验证目录/进程已清理
