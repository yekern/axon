# 快速开始与安装

> 状态:已确认|日期:2026-12-17
> 关联代码:`cmd/`、`scaffold/`、`bootstrap/`、`README.md`
> 契约:[core-architecture.md](../architecture/core-architecture.md)、[scaffold.md](../architecture/scaffold.md)
> 取代:无|被取代:无

本手册从零开始：准备环境 → 安装/构建 CLI → 生成项目 → 启动并验证。项目目录的详细说明见 [project-structure.md](project-structure.md)，所有配置段见 [configuration.md](configuration.md)。

## 1. 环境准备

确认 Go 版本（框架 `go.mod` 要求 **1.27.3+**）：

```bash
go version
```

准备 Redis。完整 `bootstrap.Bootstrap` 启动(`serve`/`worker`/`token:issue`/业务命令)会校验 `[redis]` 连通性，即使业务暂时只用 memory cache 也需要 `[redis]` 可连接（默认 `127.0.0.1:6379`）。维护命令 `migrate`/`migrate:*`/`seed`/`routes:list` 走最小 boot profile，仅需配置/日志/DB，可在 Redis 未启动时执行。本地可用 Docker：

```bash
docker run --rm -d --name axon-redis -p 6379:6379 redis:7-alpine
# 或本机已有 redis-server 并监听 6379
```

SQLite 是生成项目的默认数据库（`storage/app.db`），不需要额外的数据库服务；SQLite 驱动依赖 CGO，本机开发默认开启 CGO，可直接 `go run .`。生产可改为 MySQL/PostgreSQL（见 [configuration.md](configuration.md)）。`axon build` 默认 `CGO_ENABLED=0`（不编译 SQLite，适合交叉编译到 Linux）；需要 SQLite 时使用 `axon build --cgo` 或显式 `CGO_ENABLED=1 go build .`。

## 2. 安装或构建 `axon` CLI

### 2.1 安装 `axon` CLI（推荐）

已发布版本（需要 Go >= 1.27.3）直接安装：

```bash
go install github.com/yekern/axon/cmd/axon@latest
axon --version    # 验证已安装版本（发布安装返回对应 tag；本地源码构建返回本地 VCS 版本或 dev）
axon --help
axon new          # 无参数列出可用模板
```

`go install` 会把 `axon` 安装到 `$(go env GOPATH)/bin`（或 `GOBIN`）；请确保该目录在 `PATH` 中。源码构建与环境变量方式相同。

本地开发或需要修改框架源码时，从源码构建：

```bash
git clone https://github.com/yekern/axon.git axon-framework
cd axon-framework
go build -o axon ./cmd
# 确认可执行
./axon --help
./axon new          # 无参数列出可用模板
export PATH="/path/to/axon-framework:$PATH"
```

> 说明：兼容旧入口 `go install github.com/yekern/axon/cmd@...` 会安装名为 `cmd` 的二进制（目录名决定二进制名）；正式安装请使用 `github.com/yekern/axon/cmd/axon@latest` 以获得 `axon` 命令名；需要固定版本时把 `@latest` 换成具体 tag（`@vX.Y.Z`）。

### 2.2 作为依赖加入已有 Go 项目

```bash
go get github.com/yekern/axon@latest
```

> 该命令需要 Go module proxy 可访问；使用本地框架源码开发时在 `go.mod` 使用 `replace`（见下）。生产项目可把 `@latest` 换成具体版本 tag 固定依赖。

如果要使用本地框架源码，在业务项目 `go.mod` 增加：

```bash
go mod edit -replace github.com/yekern/axon=/path/to/axon-framework
go mod tidy
```

已有项目最小入口（把 `bootstrap.Run` 接入自己的 `main.go`；更推荐用 `axon new` 生成完整骨架）：

```go
package main

import (
	"fmt"
	"os"

	"github.com/yekern/axon/bootstrap"
)

func main() {
	if err := bootstrap.Run(bootstrap.Options{
		Name:    "myapp",
		Version: "0.1.0",
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
```

- `bootstrap.Run` 会构建内置命令（`serve`、`migrate`、`seed`、`routes:list`、`key:generate`）并在需要时惰性启动应用；`migrate`/`migrate:*`/`seed`/`routes:list` 使用最小 boot profile（跳过 Redis/WebSocket/notification/queue 与 cron 启动），`serve` 等完整命令仍要求完整依赖。

## 3. 创建项目

在希望存放项目的目录执行（`new` 的目标目录取 module path 最后一段，目录必须不存在或为空，生成器会拒绝覆盖）：

```bash
axon new example.com/demo
cd demo
# 从本地框架源码构建的 CLI 会自动在 go.mod 写入 replace 指向当前框架目录；
# 从已发布版本构建的 CLI 写入真实版本，无需 replace。可直接执行：
go mod tidy
```
> 手工添加框架依赖且使用本地源码开发时，先执行
> `go mod edit -replace github.com/yekern/axon=/path/to/axon-framework && go mod tidy`。

生成结果包括：

- `main.go`：`bootstrap.Run(bootstrap.Options{Providers: app.Providers, Commands: app.Commands, Configure: app.Configure, ConfigSections: appconfig.Sections()})`
- `.env` 与 `.env.example`：`axon new` 自动生成随机 `APP_KEY` 和 `JWT_SECRET`；`.env` 已 gitignore，`.env.example` 列出推荐短名（`APP_ENV`、`SERVER_PORT`、`DB_*`、`REDIS_ADDR`、`JWT_*` 等）
- `config.toml`：完整注释版配置（默认值可运行），环境相关项使用 `${VAR:-default}` 短名占位符
- `config/`（`config.go` 注册表 + `payment.go` 示例类型化配置段）、`app/`（ServiceProvider/路由/命令/中间件/代码级配置）、`internal/`（handler/service/model/repository/事件/任务等）、`database/{factories,seeders,migrations}`、`views/`、`locales/`、`public/`、`examples/`
- `README.md`：生成项目自己的命令与 `axon make` 速查

查看生成内容：

```bash
go run . routes:list
go run . --help
```

## 4. 初始化并启动

```bash
# 创建 SQLite 文件并执行 database/migrations/*.sql（首次会创建表）
go run . migrate

# 写入 starter 示例数据（可跳过）
go run . seed

# 启动 HTTP 服务 + 静态文件 + cron 调度器（Ctrl+C / SIGTERM 优雅退出）
go run . serve
```

看到监听日志后，另开终端验证：

```bash
curl -i http://127.0.0.1:8080/healthz
curl -i http://127.0.0.1:8080/readyz
curl -s 'http://127.0.0.1:8080/api/ping?name=axon'
curl -s http://127.0.0.1:8080/ | head
```

预期：

- `/healthz`：200（进程存活）
- `/readyz`：200（database、redis、queue、cron 探针均正常；任一探针失败返回 503 与明细）
- `/api/ping?name=axon`：统一 JSON 响应 envelope，`data.message` 包含 `axon`
- `/openapi.json`：OpenAPI 3.0 JSON；浏览器访问 `/docs` 打开 Scalar API 文档 UI（`[api_docs] enabled=true` 时）;也可用 `go run . docs:generate --out docs/openapi.json` 导出文件
- `/`：starter 页面（`views/home.html`，i18n 模板渲染）

### 验证鉴权

```bash
TOKEN=$(go run . token:issue u1 --roles admin 2>/dev/null | sed -n 's/^access_token=//p')
curl -i http://127.0.0.1:8080/api/me                              # 无 token: 401
curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/api/me
```

`token:issue` 在 production 需要 `--force`；生成项目默认 `env=local`。

### 验证异步 worker

新开终端（保持 Redis 运行）：

```bash
go run . worker
```

worker 会运行事件桥、通知消费者和 `internal/jobs` 注册的 job；收到 SIGTERM 后优雅退出。

### 验证表单与 CSRF

```bash
curl -s -c /tmp/axon-cookies http://127.0.0.1:8080/prefs | grep -o 'name="_csrf" value="[^"]*"'
```

`GET /prefs` 会建立 session 并渲染 CSRF 隐藏字段；浏览器打开 `/prefs` 提交表单可体验 session + 业务 cookie + CSRF 流程。

## 5. 常用开发命令

生成项目已带 `Post` 模型/迁移/仓储、`posts` 工厂/seeder 和 `UserRegistered` 事件监听器；`make` 拒绝覆盖已有文件。下面用新名字演示，全部命令可直接在生成项目根目录运行：

```bash
axon make model Article --fields "title:string body:string"
axon make repository Article
axon make handler Article
axon make test Article
axon make request CreateArticle --fields "title:string"
axon make service Article
axon make task Cleanup
axon make provider Invoice
axon make command Sync
axon make middleware Auth
axon make migration create_articles
axon make factory Article
axon make seeder Article
axon make event ArticlePublished
axon make listener SendArticleEmail
axon make job SendMail
axon make notification OrderPaid
axon make policy Article
```

生成物与接入方式见 [cli-scaffold.md](cli-scaffold.md) 与 [project-structure.md](project-structure.md)。

```bash
go test ./...
go run . migrate:status
go run . migrate:rollback
go run . key:generate
```

> `migrate:fresh` 会删除全部表（破坏性操作），production 需显式 `--force`；`seed` 在 production 也需 `--force`。

## 6. 常见问题与排错

| 现象 | 原因/处理 |
|---|---|
| `bootstrap: app.key is required` 或 `crypt: invalid key` | 缺少/错误 `APP_KEY`（旧模板为 `AXON_APP_KEY`）。生成项目检查 `.env` 是否存在；已有项目运行 `go run . key:generate` 生成 `.env` 兼容的两行输出（新项目 `APP_KEY=...` / `JWT_SECRET=...`，旧模板项目沿用 `AXON_*` 名称），命令只打印到 stdout，需把输出写入 `.env`（例如覆盖写入 `go run . key:generate > .env`）后重启。`app.key` 必须是 base64 编码的 32 字节（`base64:...`）。 |
| `bootstrap: redis ... connection refused` | `serve`/`worker`/业务命令会校验 Redis 连通性，请启动本地 Redis 或把 `[redis] addr` 指向可用实例；`migrate`/`migrate:*`/`seed`/`routes:list` 使用最小 boot profile，不受 Redis 不可达影响。 |
| `cron: distributed lock requires a multi-instance cache backend...` | `app.env=production` 且 `[cron] enabled=true`、`lock_ttl>0` 时，`[cache] driver` 必须是共享的 `redis` 或 `database`；`memory`/`ristretto` 只支持单实例。 |
| 双机部署定时任务重复执行 | 检查两台是否共享 `[cache] driver=redis`（同一 Redis addr/db）或 `database`、`lock_ttl>0`、`app.env` 是否为 production；默认模板 `cache=memory` 不适合多实例。详见 [cron.md](cron.md)。 |
| `go mod tidy` 下载 `github.com/yekern/axon` 失败 | 检查 `GOPROXY`、Go 版本(>=1.27.3)和版本标签是否正确；若使用本地源码开发，添加 `go mod edit -replace github.com/yekern/axon=/path/to/axon-framework && go mod tidy`；或从本地源码构建 `axon` 后执行 `axon new`（会自动写入 replace）。 |
| `database ... table cache_entries/queue_jobs does not exist` | 使用了 database 驱动但未迁移；执行 `go run . migrate`（production 不自动建表）。 |
| `sms: driver "log" is not allowed in production` / `mail: ...` | production 禁止 `log` 驱动；在 `config.toml` 配置真实厂商配置。 |
| 端口被占用 | 在 `.env` 设置 `SERVER_PORT=18080`（或临时 `SERVER_PORT=18080 go run . serve`）；兼容 `AXON_SERVER_PORT`。 |
| 修改了配置但未生效 | 静态配置不是热加载；重启进程。确认 `--config` 路径、当前工作目录的 `.env` 与环境变量优先级（见 [configuration.md](configuration.md)）；业务配置段可在线覆盖 `Section.Set/SetTemp`。 |
| `axon new` 拒绝生成 | 目标目录已存在且非空；换目录名或清理目标目录（生成器不会覆盖）。 |
| `make` 拒绝生成 | 目标文件已存在；确认名称合法（字母/数字/下划线，不以 `_`/数字开头），`migration` 会自动生成新版本号。 |

## 7. 下一步

1. 阅读 [project-structure.md](project-structure.md)，理解目录职责、请求链路和 `ServiceProvider` 扩展点。
2. 阅读 [configuration.md](configuration.md)，按环境配置 `.env` / `config.toml` 与生产安全项。
3. 按功能查看 [docs/manual/README.md](README.md) 中的能力手册（路由、鉴权、数据库、队列、cron、存储等）。
4. 设计契约与边界见 [docs/architecture/framework-overview.md](../architecture/framework-overview.md)。
