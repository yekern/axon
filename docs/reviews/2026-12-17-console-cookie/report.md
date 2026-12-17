# Console 自定义命令与 Cookie 包验收快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联代码:`bootstrap/run.go`、`scaffold/`、`cookie/`、`config/cookie.go`、`app_cookie.go`、`router/context_cookie.go`
> 契约:[scaffold.md](../../architecture/scaffold.md)、[cookie.md](../../architecture/cookie.md)
> 取代:无|被取代:无

> 快照只读:记录自定义命令脚手架与 cookie 包落地的验收证据,不回写历史结论。

## 变更摘要

- **自定义命令 console**:
  - `bootstrap.NewRootCommand` 对业务 `CommandProvider` 新注册的命令(RunE/Run,含嵌套子命令)自动 `defer shutdownBooted()`,命令返回或报错都会执行 close hooks + `logger.Sync()`。
  - 脚手架新增 starter `app/console/hello.go`(`hello [name]` 惰性 boot 后读取 app),`app/providers.go` 默认注册 `appconsole.NewHello()`。
  - `axon make command <Name>` 生成 `app/console/<name>.go`(`package console`,`CommandProvider` 骨架);make 类型扩为九类。
- **Cookie 包**:
  - 新增 `cookie` 包:默认属性来自 `[cookie]`,支持 raw/签名/加密 cookie、单次属性覆盖、Set-Cookie 同名去重、删除;配置启动校验。
  - bootstrap 装配 `cookie.New(cfg.Cookie, cipher)`,提供 `Application.Cookie()` 与 `router.Context.Cookies()`。
  - session cookie 行为保持不变。

## 验收命令与结果

| 验收项 | 命令 | 结果 |
|---|---|---|
| 业务命令清理 | `go test ./bootstrap -run 'TestBusinessCommandTeardown|TestNewRootCommandSubcommands'` | 通过;业务命令 RunE 返回 error 后 close hook 仍执行 |
| 脚手架模板 | `go test ./scaffold` | 通过;生成 `app/console/hello.go`、providers 注册 `appconsole.NewHello()`、`make command` 生成 `app/console/backup.go` |
| Cookie 单测 | `go test ./cookie` | 通过;默认属性/覆盖/去重/删除/签名篡改/加密错密钥/无 cipher 均覆盖 |
| Context/引导接入 | `go test ./router -run TestContextCookies`、`go test ./bootstrap -run 'TestBootstrapCookie|TestBootstrapRejectsInvalidCookieConfig'` | 通过;`c.Cookies()` 读写、`app.Cookie()` 注入、非法配置启动拒绝 |
| 配置默认值 | `go test ./config` | 通过;cookie 默认 `path=/`、`http_only=true`、`secure=false`、`same_site=lax`、`max_age=0` |
| 全量 | `go build ./... && go vet ./... && go test ./...` | 通过 |
| 并发验证 | `go test -race ./cookie ./router ./scaffold`、`go test -race ./bootstrap -run 'TestBootstrapCookie|TestBootstrapRejectsInvalidCookieConfig'` | 通过 |

## 端到端冒烟(生成项目)

```bash
go build -o /tmp/axonbin ./cmd
tmp=$(mktemp -d); cd "$tmp"
/tmp/axonbin new example.com/demo
cd demo
printf '\nreplace github.com/yekern/axon => /Users/maple/Code/axon-framework\n' >> go.mod
go mod tidy
go build ./...
go run . hello World
/tmp/axonbin make command Backup
go build ./...
go run . routes:list
```

预期与实测:
- `go run . hello World` 输出 `hello, World (app=demo env=local)` 并正常退出(命令 boot 后资源已 teardown)。
- `make command Backup` 生成 `app/console/backup.go`,项目仍可 `go build ./...`。
- `routes:list` 仍输出 `GET /`、`GET /api/ping`、`POST /api/echo`、`/healthz`、`/readyz`。
- 生成项目 `config.toml` 含 `[cookie]` 默认段,生成的 `app/providers.go` 注册 hello 命令。
- 实测输出:`hello, World (app=demo env=local)`;`routes:list` 输出 `GET /`、`GET /api/ping`、`POST /api/echo`、`GET /healthz`、`GET /readyz`;`make command Backup` 生成 `app/console/backup.go` 后 `go build ./...` 通过。

## 备注

- 业务命令若自身不调用 `boot()`,结束时的 `shutdownBooted()` 是幂等的(无 hooks/logger 未初始化时安全 no-op)。
- `make command` 新生成命令不会自动插入 `app.Commands`,与 `make provider` 一致需手动追加到 `app.Commands` 切片。
