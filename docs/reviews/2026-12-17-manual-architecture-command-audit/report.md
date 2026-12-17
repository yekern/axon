# 功能手册与架构文档命令示例复核快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联文档:`docs/manual/*.md`、`docs/architecture/*.md`、`scaffold/templates/README.md.tmpl`
> 取代:无|被取代:无

## 1. 检查方法

- 提取 `docs/manual/` 与 `docs/architecture/` 中所有 shell/命令代码块与 `go test` 验收命令。
- 提取全部 `go test ./pkg -run '正则'` 到 `-list` 校验至少匹配一个真实测试，并实际运行这些命令。
- 在临时生成项目内执行文档中的生成、迁移、填充、鉴权、CSRF、i18n、HTTP、worker、18 类 `axon make` 命令。

## 2. 发现并修正

- **CLI 与生成项目命令归属混淆**:`docs/manual/cli-scaffold.md` 原把 `axon serve/migrate/seed/routes:list` 当作运行应用命令；框架 `axon` 二进制不加载业务 `Providers/Commands/Configure`。已改为：`axon` 用于 `new`/`make`/`key:generate`；应用内命令用生成项目入口 `go run . <command>`。
- **架构文档命令前缀**:`docs/architecture/{cache,database,queue,factory,framework-overview}.md` 中 `axon migrate` / `axon seed` 等改为生成项目可执行的 `go run . migrate` / `go run . seed`；`make ...` 补充 `axon make` 或文档级说明。
- **无效测试命令**:`docs/manual/testing.md` 中 `go test ./handler_pkg -run TestHello -v` 指向不存在的包，改为真实可运行的 `go test ./bootstrap -run TestBootstrapCookie -v`，并补充生成项目内测试示例；`docs/architecture/testing.md` 的泛化 `go test ./x -run '...'` 改为真实示例 `go test ./captcha -run 'TestImage|TestVerify'`。
- **测试选择器核验**:架构文档中的 `-run` 验收命令均用 `go test -list` 核对并实际运行，覆盖 captcha/cookie/config/cron/crypt/csrf/database/event/factory/filesystem/i18n/logger/mail/queue/router/session/sms/testutil/validate 等，全部匹配并退出 0。
- **命令前置条件/占位符**:
  - `docs/manual/{auth,csrf,http,i18n,validate}.md` 的 curl 示例标明需先 `go run . serve`（curl 本身已在生成项目上实测）。
  - `docs/manual/README.md` 的 `cd <project>` 改为可执行的 `cd demo`。
  - `docs/manual/worker.md` 的 `kill -TERM <pid>` 改为可执行脚本：构建临时二进制、后台启动、轮询等待 `worker started` 日志后再 SIGTERM、`wait` 检查退出码；实测退出 0。
  - `docs/manual/queue.md` 的 worker 输出根据是否生成 `SendMail` job 标注 `[demo]` / `[demo send_mail]`。
- **make 命令统一**:`docs/manual/{README,auth,cron,database,factory-seed,cli-scaffold}.md` 与 `scaffold/templates/README.md.tmpl` 中命令形态 `make <kind>` 统一为 `axon make <kind>`（生成项目根目录执行）；`cli-scaffold.md` 的 18 类生成表全部加 `axon make` 前缀。
- **架构概览目录修正**:`docs/architecture/framework-overview.md` 的 `cmd/`、`bootstrap/`、`scaffold/`、`queue/` 目录树与当前实际文件同步。

## 3. 复核结果

- `docs/manual` 与 `docs/architecture` 内所有 `go test ... -run ...` 验收命令均匹配真实测试并通过（唯一原来的泛化占位 `./x` 与不存在的 `./handler_pkg` 已修正）。
- 生成项目实测通过：`migrate`、`seed`、`routes:list`、`hello`、`token:issue`、`key:generate`(stdout 2 行)、`migrate:status/rollback/fresh`、`serve` 全部端点与 CSRF/i18n/echo、退出码 0；`axon make migration CreatePosts`、`make task SendDigest`、`make handler User && make test User`、`make job SendMail`、`make policy Post` 生成后可 `go build ./...` 且 `go test ./...` 通过；worker 文档脚本 graceful 退出 0。
- `go test ./scaffold ./bootstrap -run 'TestGenerate|TestKeygen|TestBootstrapCookie' -count=1` 通过。
- 文档链接检查：`ALL_LINKS_OK`。
