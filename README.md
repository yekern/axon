# Axon Framework

Go 单体应用框架（Laravel-for-Go 风格）：**扁平装配、开箱即用的能力 + 脚手架生成业务项目**。
框架本身是 Go module `github.com/yekern/axon`；业务项目通过 `axon new` 生成，不复制框架代码，只 import 框架库。

内置能力：HTTP 路由与统一响应、固定中间件链、JWT 多守卫鉴权/RBAC/Policy、Session/CSRF/Cookie、GORM Repository/迁移/工厂/填充、Redis/cache/分布式锁、队列（Redis/database/RocketMQ/RabbitMQ/NSQ/sync）、事件/异步 worker、通知、邮件、短信、文件存储（local/S3/OSS/COS/OBS/Kodo）、cron（多实例 leader 租约）、WebSocket、i18n、模板视图/Vite、验证码、表单校验、通用工具 `util`（字符串/切片/日期/数字/类型转换）、API 文档（OpenAPI 3 + Scalar UI）、类型化配置段（分文件 TOML 合并 + 运行时覆盖）、日志/追踪、配置与 CLI 脚手架。

> 第一次使用请直接看 [docs/manual/getting-started.md](docs/manual/getting-started.md)；目录说明见 [docs/manual/project-structure.md](docs/manual/project-structure.md)；完整配置说明见 [docs/manual/configuration.md](docs/manual/configuration.md)。能力级文档索引在 [docs/manual/README.md](docs/manual/README.md)。

## 环境要求

- Go **1.27.3+**（见 `go.mod`）
- Redis（**当前 bootstrap 启动时会校验 `[redis]` 连通性**，默认 `127.0.0.1:6379`；SQLite 默认库不需要数据库服务）
- SQLite 驱动依赖 CGO（本机开发默认可用）；`axon build` 默认 `CGO_ENABLED=0`，不编译 SQLite，便于交叉编译到 Linux；需要 SQLite 时使用 `axon build --cgo` 或 `CGO_ENABLED=1 go build .`
- 可选：Git、Docker（用于本地快速启动 Redis）

本地启动 Redis 示例：

```bash
docker run --rm -d --name axon-redis -p 6379:6379 redis:7-alpine
```

## 安装

### 方式一：安装 `axon` CLI

已发布版本（需要 Go >= 1.27.3）直接安装：

```bash
go install github.com/yekern/axon/cmd/axon@latest
axon --version              # 验证已安装版本（发布安装返回对应 tag；本地源码构建返回本地 VCS 版本或 dev）
axon --help
axon new                    # 无参数时列出可用模板
```

本地开发或需要修改框架源码时，从源码构建：

```bash
git clone https://github.com/yekern/axon.git axon-framework
cd axon-framework
go build -o axon ./cmd
export PATH="$PWD:$PATH"   # 或把 ./axon 移到 PATH 中
axon --help
```

### 方式二：作为 Go 依赖引入已有项目

```bash
go get github.com/yekern/axon@latest
```

> 框架已发布到 Go module proxy；使用本地框架源码开发时在业务项目 `go.mod` 加
> `replace github.com/yekern/axon => /path/to/axon-framework`，再执行 `go mod tidy`。
> 需要固定版本时把 `@latest` 换成具体 tag（`@vX.Y.Z`），生产项目建议固定版本。
> 从本地框架源码构建的 `axon` CLI 执行 `axon new` 时会自动写入 `replace` 指向当前框架目录，并写入 `v0.0.0` 占位依赖；通过 `go install github.com/yekern/axon/cmd/axon@latest`（或指定版本 tag）安装的发布版写入真实框架版本，不写 replace。
> 兼容入口 `go install github.com/yekern/axon/cmd@...` 也会生成名为 `cmd` 的二进制；新安装请使用 `.../cmd/axon` 以获得 `axon` 命令名。

## 快速开始（5 分钟）

前置：Redis 已在 `127.0.0.1:6379` 运行（见上）。

```bash
# 1) 生成项目（目录名取 module 最后一段：demo）
axon new example.com/demo
cd demo

# 本地源码构建的 CLI 已在 go.mod 自动写入 replace；发布版写入真实版本。
# 若手工创建项目且框架未发布，仍可手动 replace：
# go mod edit -replace github.com/yekern/axon=/path/to/axon-framework
go mod tidy

# 2) 初始化数据（默认 SQLite: storage/app.db）
go run . migrate
go run . seed

# 3) 启动 HTTP + 静态资源 + cron（Ctrl+C / SIGTERM 优雅退出）
go run . serve

# 4) 构建可执行文件（默认 CGO_ENABLED=0；交叉编译到 Linux；需要 SQLite 时加 --cgo）
axon build
axon build --os linux --arch amd64
```

另开终端验证：

```bash
curl -i http://127.0.0.1:8080/healthz          # 200
curl -i http://127.0.0.1:8080/readyz           # 200（DB/Redis/queue/cron 探针）
curl -s  'http://127.0.0.1:8080/api/ping?name=axon'
curl -s  http://127.0.0.1:8080/ | head          # starter 页面（i18n 模板）
curl -s  http://127.0.0.1:8080/openapi.json | head # OpenAPI 3(浏览器访问 /docs 查看 Scalar UI)

# 鉴权：签发演示 JWT（production 需 --force）
TOKEN=$(go run . token:issue u1 --roles admin 2>/dev/null | sed -n 's/^access_token=//p')
curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/api/me

# 异步消费者单独运行（事件桥/通知/注册 job）
go run . worker
```

生成项目自带 `.env`（随机 `AXON_APP_KEY` / `AXON_JWT_GUARDS_DEFAULT_SECRET`，已 gitignore）、`config.toml`（完整注释版默认配置）、starter 页面/API/鉴权/WebSocket/数据库/事件/任务示例。生成器**拒绝覆盖非空目录或已有文件**。

## 生成项目目录结构

```text
demo/
├── main.go                    # bootstrap.Run(bootstrap.Options{Providers, Commands, Configure, ConfigSections})
├── go.mod / go.sum            # 依赖 github.com/yekern/axon
├── config.toml                # 完整注释配置（默认值可运行）
├── config/                    # 业务类型化配置段（config.go 注册表 + payment.go 示例）
├── .env / .env.example        # 本地密钥（.env 已 gitignore，启动自动加载）
├── README.md                  # 生成项目自己的命令/make/能力速查
├── app/                       # 根包只保留组装
│   ├── providers.go           # ServiceProvider 接口 + providerList(...) 聚合 + Commands
│   ├── providers/             # 业务 Provider 子包（package providers）
│   │   ├── app.go             # AppServiceProvider（Bind factories/seeders/policies）
│   │   ├── routes.go          # RouteServiceProvider（业务中间件 + 路由注册）
│   │   ├── events.go          # EventServiceProvider（事件/监听器绑定）
│   │   └── cron.go            # CronServiceProvider（内部任务注册）
│   ├── middleware.go          # 业务中间件列表组装（make middleware 生成到 app/middleware/）
│   ├── configure.go           # 代码级配置（动态 disks/connections 等）
│   ├── routes/                # routes.go + web.go / api.go / ws.go
│   └── console/               # hello / token:issue / worker 业务命令
├── internal/
│   ├── models/                # gorm 模型（starter Post）
│   ├── repositories/          # Repository 仓储（starter Post）
│   ├── services/              # 业务服务
│   ├── handlers/              # HTTP handler（home/ping/auth）
│   ├── requests/              # 请求 DTO + BindAndValidate
│   ├── events/                # 事件结构 + 注册表
│   ├── listeners/             # 事件监听器
│   ├── jobs/                  # 队列 job + 注册表
│   ├── notifications/         # 通知定义
│   ├── policies/              # 资源级授权 Policy
│   └── tasks/                 # cron 任务注册表
├── database/
│   ├── factories/             # 模型工厂（init 注册）
│   ├── seeders/               # 数据填充（init 注册）
│   └── migrations/            # goose SQL 迁移（starter 00001_create_posts.sql）
├── views/                     # html/template 页面
├── locales/                   # i18n TOML 语言包
├── public/                    # 静态资源（/robots.txt 等；提交进 git）
├── examples/                  # 各能力可编译示例（不注册路由）
└── storage/                   # 运行时数据（sqlite/上传/日志；git 忽略）
```

更完整的目录职责、请求链路和“新增功能该改哪”见 [docs/manual/project-structure.md](docs/manual/project-structure.md)。

## 配置怎么读

- **加载顺序（低 → 高）**：代码默认值 → `config.toml` → `.env`/进程环境变量 `AXON_*` → `bootstrap.Options.Configure`（代码级覆盖，适合动态 map）;业务配置段再合并 `config/*.go` 默认值 → `config.toml [section]` → `<section>.toml` → `AXON_<SECTION>_*` → 运行时 `Section.Set/SetTemp`（详见 [configuration.md](docs/manual/configuration.md)）。
- **环境变量映射**：`AXON_` + 配置路径大写、`.` 替换为 `_`。例：`app.env` → `AXON_APP_ENV`；`server.port` → `AXON_SERVER_PORT`；`jwt.guards.default.secret` → `AXON_JWT_GUARDS_DEFAULT_SECRET`。
- **`.env`**：启动时自动读取（不覆盖已有进程环境变量）；`config.toml` 用 `${AXON_APP_KEY}` / `${AXON_JWT_GUARDS_DEFAULT_SECRET}` 引用，密钥不要提交。
- **`--config <path>`**：覆盖默认 `./config.toml` 路径。
- **常用段**：`[app]`、`[server]`、`[database.connections.<name>]`、`[redis]`、`[cache]`、`[jwt.guards.<name>]`、`[log]`、`[http_client]`、`[queue.*]`、`[cron]`、`[storage.disks.<name>]`、`[session]`、`[cookie]`、`[csrf]`、`[cors]`、`[ratelimit]`、`[i18n]`、`[view]`、`[vite]`、`[ws]`、`[captcha]`、`[sms]`、`[mail]`、`[tracing]`、`[api_docs]`;业务自定义段 `[payment]` 等由生成项目 `config/*.go` 注册。
- **production 安全校验**：`app.env=production` 时自动启用 JSON/文件日志 preset（显式设置除外）、禁用 AutoMigrate、拒绝 sms/mail `log` 驱动、要求 `app.key`；`session/cookie SameSite=None` 必须配 `Secure`；CORS `*` 不能配 credentials；cron 启用且 `lock_ttl>0` 时要求共享 `redis`/`database` cache；queue `sync` 及无地址的 rocketmq/rabbitmq/nsq 被拒绝；云存储盘必须有凭据。

完整配置字段、默认值、生产校验和多实例清单见 [docs/manual/configuration.md](docs/manual/configuration.md)，键名总契约见 [docs/architecture/framework-overview.md](docs/architecture/framework-overview.md) §6。

## 多实例部署要点

- `[cache] driver=redis`（或 `database`）共享；`[ratelimit] driver=redis`；队列使用共享 `redis`/database/broker。
- `cron.lock_ttl > 0`（默认 60）使用跨周期 leader 租约，同一任务只由一个实例执行；生产用 memory/ristretto 会启动失败。
- 每个实例 `app.snowflake_node` 必须不同（0..1023）；`app.env=production`、配置真实 mail/sms/存储凭据；HTTPS 部署建议 `session.secure=true` / `cookie.secure=true` 并设置 `app.url`。

## 文档地图

| 文档 | 内容 |
|---|---|
| [docs/manual/getting-started.md](docs/manual/getting-started.md) | 安装、创建项目、启动步骤、验证、常见问题 |
| [docs/manual/project-structure.md](docs/manual/project-structure.md) | 生成项目目录结构、请求链路、ServiceProvider、扩展位置 |
| [docs/manual/configuration.md](docs/manual/configuration.md) | 全局配置加载、类型化业务配置段与多文件合并、运行时覆盖、全配置段说明、生产校验 |
| [docs/manual/api-docs.md](docs/manual/api-docs.md) | 接口文档：路由元数据、DTO schema 推导、docs:generate、Scalar UI |
| [docs/manual/README.md](docs/manual/README.md) | 能力使用手册索引（29 篇：路由/鉴权/队列/cron/存储/通用工具/API 文档…） |
| [docs/architecture/framework-overview.md](docs/architecture/framework-overview.md) | 框架总体设计与配置总契约 |
| [docs/architecture/core-architecture.md](docs/architecture/core-architecture.md) | 组合根、扁平装配、bootstrap、路由/响应/权限、CLI |
| [docs/architecture/scaffold.md](docs/architecture/scaffold.md) | `axon new` / `make` 与生成项目模板 |
| [docs/architecture/agent-guide.md](docs/architecture/agent-guide.md) | AI Agent 指南生成（`axon agent:init` / `AGENTS.md` / Skill） |
| [docs/README.md](docs/README.md) | 仓库全部文档索引（含设计/计划/评审快照） |

## 常用命令速查

```bash
# 项目内
go run . serve                  # HTTP + 静态资源 + cron
go run . worker                 # 异步消费者（事件桥/通知/注册 job）
go run . migrate                # 迁移（另有 migrate:status / migrate:rollback / migrate:fresh）
go run . seed                   # 数据填充（production 需 --force）
go run . seed --only posts      # 只运行指定 seeder（逗号分隔）
go run . routes:list            # 路由/权限/守卫清单
go run . docs:generate --out docs/openapi.json # 生成 OpenAPI 3 文档
go run . token:issue u1 --roles admin
go run . hello World
go test ./...

# 代码生成（在项目根目录；starter 已有 Post 模型/迁移/仓储/工厂/seeder，
# 直接复用同名会被拒绝覆盖，下面用 Article 演示新资源）
axon make model Article --fields "title:string body:string"
axon make repository Article
axon make handler Article
axon make test Article
axon make task Cleanup
axon agent:init --skill         # 生成/更新 AGENTS.md 与 SKILL.md（已存在需 --force）

# 框架仓库自身
go build ./... && go vet ./... && go test ./...
go test -race ./...
```

更多命令与生成物约定见 [docs/manual/cli-scaffold.md](docs/manual/cli-scaffold.md)。

## 许可证

本项目采用 [MIT License](LICENSE)。
