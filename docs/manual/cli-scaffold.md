# CLI、Console、make 与项目模板

> 状态:已确认|日期:2026-12-17
> 关联代码:`command.go`、`bootstrap/run.go`、`bootstrap/{serve,migrate,routes,seed,keygen}.go`、`cmd/`、`scaffold/`
> 契约:[core-architecture.md](../architecture/core-architecture.md) §6、[scaffold.md](../architecture/scaffold.md)
> 取代:无|被取代:无

## 1. 框架 CLI(axon)

构建框架命令:`go build -o axon ./cmd`。内置命令:

| 命令 | 说明 |
|---|---|
| `axon serve` | 启动 HTTP/静态/cron,优雅关闭 |
| `axon migrate` / `migrate:rollback` / `migrate:status` / `migrate:fresh` | goose 迁移管理 |
| `axon routes:list` | 打印路由/权限清单 |
| `axon key:generate` | 生成 `app.key`(base64 32B)与 `jwt.secret` |
| `axon seed [--only a,b] [--force]` | 运行注册 seeder;production 无 `--force` 拒绝 |
| `axon new <module> [--template default]` | 生成业务项目骨架;无参列出模板 |
| `axon make <kind> <Name> [--fields ...]` | 在生成项目目录内生成单文件 |

- `--config <path>` 全局 flag 指定配置文件(默认 `./config.toml`);命令惰性 boot,`key:generate`/`help` 不需要加载配置/DB。

## 2. 生成项目命令

生成项目的 `main.go` 调用 `bootstrap.Run(bootstrap.Options{Providers: app.Providers, Commands: app.Commands, Configure: app.Configure})`:

- 框架内置命令:serve/migrate*/routes:list/key:generate/seed;
- 业务 starter 命令:`hello`(演示惰性 boot)、`token:issue`(演示 JWT 签发,production 需 `--force`)、`worker`(异步消费者,见 [worker.md](worker.md))。

自定义业务命令实现 `axon.CommandProvider`:

```go
type CommandProvider interface {
    Register(root *cobra.Command, boot func() (*axon.Application, error)) error
}

type ReportCommand struct{}
func NewReport() *ReportCommand { return &ReportCommand{} }
func (c *ReportCommand) Register(root *cobra.Command, boot func() (*axon.Application, error)) error {
    cmd := &cobra.Command{
        Use: "report:daily",
        Short: "生成日报",
        RunE: func(cmd *cobra.Command, args []string) error {
            app, err := boot() // 惰性启动完整 Application
            if err != nil { return err }
            _ = app // 可访问 DB/Cache/Logger 等
            return nil
        },
    }
    root.AddCommand(cmd)
    return nil
}
```

- 把 `NewReport()` 加入 `app.Commands` 切片即可注册。
- `bootstrap.NewRootCommand` 会在业务命令注册后自动包装新命令树(包含挂在已有父命令下的新子命令):`RunE`/`Run` 结束时执行 `shutdownBooted()`(close hooks + `logger.Sync()`),无论成功还是返回错误,资源不泄漏。
- 生成:`axon make command Report` -> `app/console/report.go`(`package console`)。

## 3. 生成项目模板与注册约定

```bash
axon new example.com/demo
cd demo
go mod tidy
go build ./...
```

目录:`app/`(providers/routes/console/middleware/configure)、`internal/`(models/services/handlers/repositories/requests/events/listeners/jobs/notifications/policies/tasks)、`database/{factories,seeders}`、`migrations/`、`views/`、`locales/`、`public/`、`examples/`、`config.toml`、`README.md`。starter 已含 `Post` 模型/迁移/仓储/工厂/填充、`/api/me` + `token:issue` 鉴权示例、`/ws` 保护路由与 `database/mail_sms/i18n` 示例文件。

| 生成器 | 输出 | 接线方式 |
|---|---|---|
| `make model <Name> --fields "name:string"` | `internal/models/<name>.go` | gorm 模型(支持 `time.Time`) |
| `make repository <Name>` | `internal/repositories/<name>.go` | `database.Repository[models.<Name>]` 仓储骨架(先生成 model) |
| `make handler <Name>` | `internal/handlers/<name>.go` | 构造 + Index;路由注册后使用 |
| `make test <Name>` | `internal/handlers/<name>_test.go` | `testutil.NewApp` handler 测试骨架(先生成 handler) |
| `make service <Name>` | `internal/services/<name>.go` | 构造注入;handler/路由引用 |
| `make request <Name> --fields ...` | `internal/requests/<name>.go` | `Bind(c)` 包装 `c.BindAndValidate` |
| `make provider <Name>` | `app/provider_<name>.go` | `package app`,append 到 `Providers` |
| `make command <Name>` | `app/console/<name>.go` | append 到 `Commands` |
| `make middleware <Name>` | `app/middleware_<name>.go` | `package app`,append `<Name>Middleware()` 到 `Middleware()` |
| `make event <Name> --fields ...` | `internal/events/<name>.go` | `init` 注册事件构造器 + `Name()` |
| `make listener <Name>` | `internal/listeners/<name>.go` | `init` 注册监听器 |
| `make job <Name>` | `internal/jobs/<name>.go` | `init` 注册 topic;`worker` 消费 |
| `make notification <Name>` | `internal/notifications/<name>.go` | 实现 `Notification`;直接 Send/SendAsync |
| `make policy <Name>` | `internal/policies/<name>.go` | `init` 调用 `auth.RegisterPolicy` |
| `make task <Name>` | `internal/tasks/<name>.go` | `init` 注册 cron 任务;provider Apply |
| `make migration <Name>` | `migrations/<ts>_<name>.sql` | goose Up/Down |
| `make factory <Name>` | `database/factories/<name>.go` | `init` 注册工厂 |
| `make seeder <Name>` | `database/seeders/<name>.go` | `init` 注册 seeder |

- 注册表自动接线:`internal/events`/`internal/listeners`/`internal/tasks` 由 `app/providers.go` 绑定;`policies`/`factories`/`seeders` 通过 blank import + `init`;`internal/jobs` 由 `worker` 命令导入。
- 需要手动 append 的:`provider`、`command`、`middleware`(各自 slice),以及 `notification` 在调用处使用。
- `make` 共 18 类;`make repository` 需先生成对应 model,`make test` 需先生成对应 handler(构造依赖变化时同步改测试)。
- 模板带 `examples/` 能力示例包(auth/cache/crypto/notification/queue_event/cron/storage_http/captcha_ws/validation/database/mail_sms/i18n),随 `go build ./...` 编译校验,可按需复制到业务。

## 4. 示例与验证

```bash
go build -o axon ./cmd
axon new example.com/demo
cd demo && go mod tidy && go build ./...
go run . routes:list
go run . hello World
go run . token:issue u1 --roles admin
go run . worker
axon make model Tag --fields "name:string"
axon make repository Tag
axon make handler Backup
axon make test Backup
axon make event OrderPaid --fields "order_id:string amount:int"
axon make listener OrderPaid
axon make job SendMail
axon make notification OrderPaid
axon make request CreateUser --fields "email:string"
axon make policy Post
axon make task Cleanup
axon make middleware Auth
go build ./...
```

- 脚手架测试:`go test ./scaffold`;端到端验收见 [docs/reviews/2026-12-17-scaffold-make-worker/report.md](../reviews/2026-12-17-scaffold-make-worker/report.md) 与 [docs/reviews/2026-12-17-capability-guide/report.md](../reviews/2026-12-17-capability-guide/report.md)。

## 5. 注意

- `make` 是一次性文件生成,不自动修改路由/Provider 切片(除 init 注册表约定的类别外),生成后按上表接线。
- 生成项目 `go.mod` 由 `axon new` 写入框架版本依赖;本地开发需在生成项目加 `replace github.com/yekern/axon => <框架目录>` 后 `go mod tidy`。
- `make factory` 生成依赖 gofakeit 的代码;若此前 tidy 移除了 gofakeit,需再次 `go mod tidy`。
