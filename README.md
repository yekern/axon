# Axon Framework

**Go 单体应用框架**（Laravel-for-Go 风格）：扁平装配、开箱即用的能力与脚手架生成业务项目。

[![Go Version](https://img.shields.io/badge/Go-1.27.3%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)
[![Module](https://img.shields.io/badge/module-github.com%2Fyekern%2Faxon-blue)](go.mod)

> Axon 本身是独立 Go module `github.com/yekern/axon`。业务项目通过 `axon new` 生成，只 `import` 框架库，不复制框架代码。

## 目录

- [特性概览](#特性概览)
- [环境要求](#环境要求)
- [安装](#安装)
- [快速开始](#快速开始)
- [生成项目结构](#生成项目结构)
- [构建与部署](#构建与部署)
- [配置说明](#配置说明)
- [CLI 命令](#cli-命令)
- [文档地图](#文档地图)
- [框架仓库验证](#框架仓库验证)
- [许可证](#许可证)

## 特性概览

| 领域 | 能力 |
|---|---|
| 应用骨架 | `bootstrap` 组合根、扁平 ServiceProvider 装配、类型化配置、zap 日志、统一 CLI、优雅退出 |
| HTTP 与 API | 路由组与中间件链、统一响应/错误码、请求校验、OpenAPI 3 + Scalar UI、静态资源与模板视图 |
| 鉴权与安全 | JWT 多守卫、RBAC、Policy 资源授权、Session/Cookie/CSRF、CORS、限流 |
| 数据访问 | GORM Repository、雪花/自增主键、goose 迁移、模型工厂与 Seeder、加密字段、缓存与分布式锁 |
| 异步与调度 | 队列（Redis / database / sync / RocketMQ / RabbitMQ / NSQ）、事件与监听器、Job Worker、通知、Mail/SMS、Cron 多实例 leader 租约 |
| 存储与集成 | 文件存储（本地/S3/OSS/COS/OBS/Kodo）、HTTP 客户端、WebSocket、验证码、i18n、OTLP 追踪 |
| 工程化 | `axon new` 脚手架、`axon make` 代码生成、`axon build` 构建与交叉编译、可裁剪驱动构建标签、AI Agent 指南生成 |

## 环境要求

- **Go 1.27.3+**（见 [`go.mod`](go.mod)）
- **Redis**：`bootstrap` 启动时默认校验 `[redis]` 连通性（默认 `127.0.0.1:6379`）；可按配置关闭未用能力
- **SQLite**：默认示例数据库，SQLite 驱动依赖 CGO，本机 `go run .` 默认开启 CGO，可零配置使用；不需要数据库服务
- **可选**：Git、Docker（本地启动 Redis 等依赖）

本地启动 Redis：

```bash
docker run --rm -d --name axon-redis -p 6379:6379 redis:7-alpine
```

> [!NOTE]
> SQLite 驱动仅在启用 CGO 时编译。`axon build` 默认使用 `CGO_ENABLED=0`，不会链接 SQLite，适合交叉编译到 Linux；需要 SQLite 时使用 `axon build --cgo` 或显式 `CGO_ENABLED=1 go build .`。

## 安装

### 1. 安装 `axon` CLI（推荐）

发布版本直接安装：

```bash
go install github.com/yekern/axon/cmd/axon@latest
axon --version
axon --help
axon new          # 无参数时列出可用模板
```

本地开发或需要修改框架源码时从仓库构建：

```bash
git clone https://github.com/yekern/axon.git axon-framework
cd axon-framework
go build -o axon ./cmd
export PATH="$PWD:$PATH"
```

兼容入口 `go install github.com/yekern/axon/cmd@...` 也可用，但会生成名为 `cmd` 的二进制；新安装请使用 `.../cmd/axon` 以获得 `axon` 命令名。

### 2. 作为 Go 依赖引入已有项目

```bash
go get github.com/yekern/axon@latest
```

> [!TIP]
> 使用本地框架源码开发时，在业务项目 `go.mod` 加入 `replace github.com/yekern/axon => /path/to/axon-framework` 后执行 `go mod tidy`。从本地源码构建的 `axon` CLI 执行 `axon new` 会自动写入这条 `replace`；发布版 CLI 则写入真实框架版本。生产项目建议固定具体 tag（`@vX.Y.Z`）。

## 快速开始

以下步骤以 `example.com/demo` 为例（目录名取 module 最后一段 `demo`），前置条件是 Redis 已在 `127.0.0.1:6379` 运行。

### 1. 生成项目并启动

```bash
axon new example.com/demo
cd demo

go mod tidy

# 初始化 starter 数据（默认 SQLite：storage/app.db）
go run . migrate
go run . seed

# 启动 HTTP 服务、静态资源与 cron（Ctrl+C / SIGTERM 优雅退出）
go run . serve
```

### 2. 验证接口

另开终端：

```bash
curl -i http://127.0.0.1:8080/healthz              # 200
curl -i http://127.0.0.1:8080/readyz               # 200（DB/Redis/queue/cron 探针）
curl -s 'http://127.0.0.1:8080/api/ping?name=axon'
curl -s http://127.0.0.1:8080/ | head              # starter 页面（i18n 模板）
curl -s http://127.0.0.1:8080/openapi.json | head  # OpenAPI 3（浏览器访问 /docs 查看 Scalar UI）

# 签发演示 JWT（production 需要 --force），访问受保护接口
TOKEN=$(go run . token:issue u1 --roles admin 2>/dev/null | sed -n 's/^access_token=//p')
curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/api/me

# 异步消费者（事件桥 / 通知 / 已注册 job）
go run . worker
```

### 3. 构建可执行文件

```bash
axon build                          # 当前平台 -> dist/demo
axon build --os linux --arch amd64  # 交叉编译 -> dist/demo-linux-amd64（默认 CGO_ENABLED=0）
axon build --cgo                    # 需要 SQLite 时开启 CGO
```

生成项目自带 `.env`（随机 `APP_KEY` / `JWT_SECRET`，已加入 `.gitignore`）、`.env.example`（列出全部推荐短名环境变量）、`config.toml`（环境相关项使用 `${VAR:-default}` 短名占位符）、`.gitignore`、`AGENTS.md`，以及 starter 页面、API、鉴权、WebSocket、数据库、事件和任务示例。生成器**拒绝覆盖非空目录或已有文件**。

## 生成项目结构

```text
demo/
├── main.go                    # 入口：bootstrap.Run(bootstrap.Options{...})
├── go.mod / go.sum            # 依赖 github.com/yekern/axon
├── config.toml                # 完整注释配置
├── config/                    # 业务类型化配置段（config.go + payment.go 示例）
├── .env / .env.example        # 本地密钥（.env 已 gitignore）/ 样例
├── .gitignore                 # 忽略 dist/、bin/、/storage/、.env、二进制/覆盖率、IDE/OS
├── README.md / AGENTS.md      # 项目说明 / AI 编码助手指南
├── app/
│   ├── providers.go           # 根组装：ServiceProvider 接口 + providerList + Commands
│   ├── providers/             # App / Route / Event / Cron Provider 子包
│   ├── middleware.go          # 业务中间件列表（make middleware 生成到 app/middleware/）
│   ├── configure.go           # 代码级配置覆盖
│   ├── drivers.go             # 可选驱动与构建标签说明
│   ├── routes/                # routes.go + web.go / api.go / ws.go
│   └── console/               # hello / token / worker 业务命令
├── internal/
│   ├── models/                # GORM 模型（starter Post）
│   ├── repositories/          # Repository 仓储
│   ├── services/ handlers/ requests/
│   ├── events/ listeners/ jobs/
│   ├── notifications/ policies/ tasks/
├── database/
│   ├── factories/ seeders/    # 模型工厂与数据填充
│   └── migrations/            # goose SQL 迁移（starter 00001_create_posts.sql）
├── views/                     # html/template 页面
├── locales/                   # i18n TOML 语言包
├── public/                    # 静态资源（提交进 git）
├── examples/                  # 各能力可编译示例（不注册路由）
└── storage/                   # 运行时数据（sqlite/上传/日志；git 忽略）
```

更完整的目录职责、请求链路与扩展位置见 [`docs/manual/project-structure.md`](docs/manual/project-structure.md)。

## 构建与部署

### `axon build`

```bash
axon build                                # 当前平台 -> dist/<app>[.exe]
axon build --os linux --arch amd64        # 单目标交叉编译 -> dist/<app>-linux-amd64
axon build --targets linux/amd64,darwin/arm64,windows/amd64 --output build
axon build --tags axon_core --version 1.2.3
axon build --cgo                          # 开启 CGO（SQLite 必需）
```

- 默认 `CGO_ENABLED=0`，不编译 SQLite 驱动，支持 macOS/Windows 交叉编译到 Linux；若环境显式设置 `CGO_ENABLED` 会沿用，`--cgo` 强制设为 `1`。
- `--version` 通过 `-ldflags -X main.version=<value>` 注入 `main.go` 的 `var version`。构建前会校验变量存在、为字符串、以字面量初始化且被实际使用；缺失或旧模板字面量版本会直接报错，不再静默忽略。
- 交叉目标或多目标自动附加 `-<os>-<arch>` 后缀，Windows 目标附加 `.exe`。
- `--tags` 支持 `axon_core`（仅核心驱动）、`axon_s3`/`axon_oss`/`axon_cos`/`axon_obs`/`axon_kodo`、`axon_sms_*`、`axon_mail_*`、`axon_rocketmq`/`axon_rabbitmq`/`axon_nsq`，以及 `axon_no_<driver>` 剔除指定驱动。

### 多实例部署要点

- **共享状态**：`[cache] driver=redis`（或 `database`）、`[ratelimit] driver=redis`、队列使用共享 `redis`/database/broker。
- **Cron 防重**：`cron.lock_ttl > 0` 时使用跨实例 leader 租约，同一任务只由一个实例执行；生产使用 memory/ristretto cache 会启动失败。
- **节点标识**：每个实例的 `app.snowflake_node` 必须不同（`0..1023`）。
- **生产安全**：`app.env=production` 自动启用 JSON/文件日志 preset（显式设置除外）、禁用 `AutoMigrate`、拒绝 sms/mail `log` 驱动、要求 `app.key`；HTTPS 部署建议 `session.secure=true` / `cookie.secure=true` 并配置 `app.url`。完整校验见 [`docs/manual/configuration.md`](docs/manual/configuration.md)。

## 配置说明

- **加载顺序（低 → 高）**：代码默认值 → `config.toml` → `.env` / 进程环境变量 → `bootstrap.Options.Configure`。
- **显式占位符（推荐）**：`config.toml` 使用短名占位符 `${VAR:-default}`（变量未设置或为空时用默认值）与 `${VAR}`（无默认值）。生成模板与 `.env.example` 统一使用 `APP_*`、`SERVER_*`、`DB_*`、`REDIS_*`、`JWT_*`、`LOG_*` 等短名；新增动态项（额外数据库连接、存储盘、JWT guard）需先在 TOML 声明结构，再通过占位符或 env 赋值。
- **自动映射（兼容层）**：未使用占位符的键仍可用 `AXON_` + 配置路径大写、`.` 替换为 `_` 覆盖，例如 `server.read_timeout` → `AXON_SERVER_READ_TIMEOUT`；该机制要求键已在默认值或 TOML 中声明。
- **业务配置段**：`config/*.go` 默认值 → `config.toml [<section>]` → 同目录 `<section>.toml` → `${VAR:-default}` 展开 / `AXON_<SECTION>_<FIELD>` → 运行时 `Section.Set/SetTemp`。
- **密钥管理**：`.env` 启动时自动加载（不覆盖已有进程环境变量）；`config.toml` 通过 `${APP_KEY}` / `${JWT_SECRET}` 引用，生成器同时写入随机值到 gitignored `.env`；旧项目的 `AXON_APP_KEY` / `AXON_JWT_GUARDS_DEFAULT_SECRET` 仍兼容。
- **配置文件路径**：`--config <path>` 覆盖默认 `./config.toml`。
- **常用配置段**：`[app]`、`[server]`、`[database.connections.<name>]`、`[redis]`、`[cache]`、`[jwt.guards.<name>]`、`[log]`、`[http_client]`、`[queue.*]`、`[cron]`、`[storage.disks.<name>]`、`[session]`、`[cookie]`、`[csrf]`、`[cors]`、`[ratelimit]`、`[i18n]`、`[view]`、`[vite]`、`[ws]`、`[captcha]`、`[sms]`、`[mail]`、`[tracing]`、`[api_docs]`；业务自定义段（如 `[payment]`）由生成项目 `config/*.go` 注册。

完整字段、默认值、生产校验与多实例清单见 [`docs/manual/configuration.md`](docs/manual/configuration.md)，键名总契约见 [`docs/architecture/framework-overview.md`](docs/architecture/framework-overview.md) §6。

## CLI 命令

### 框架 CLI（`axon`）

| 命令 | 说明 |
|---|---|
| `axon new <module> [--minimal]` | 生成业务项目骨架（默认模板 / 最小 API 模板）；无参数列出模板 |
| `axon make <kind> <Name> [--fields ...]` | 在项目根目录生成业务文件（支持 `<dir>/<Name>` 子目录，除 migration） |
| `axon build [--os ...] [--arch ...] [--targets ...] [--cgo]` | 构建项目二进制到 `dist/`，支持多目标交叉编译、`--tags`、`--ldflags`、`--version` |
| `axon agent:init [--force] [--skill]` | 生成或更新业务项目 `AGENTS.md` 与 `SKILL.md` |

### 项目内命令（`go run .`）

| 命令 | 说明 |
|---|---|
| `serve` | 启动 HTTP 服务、静态资源与 cron |
| `worker` | 运行异步消费者（事件桥 / 通知 / 注册 job） |
| `migrate` / `migrate:status` / `migrate:rollback` / `migrate:fresh` | goose 数据库迁移 |
| `seed [--only a,b]` | 运行数据填充（production 需 `--force`） |
| `routes:list` | 路由 / 权限 / 命名路由清单 |
| `docs:generate --out docs/openapi.json` | 生成 OpenAPI 3 文档 |
| `token:issue <user-id> [--roles admin]` | 签发演示 JWT（production 需 `--force`） |
| `key:generate` | 输出 `.env` 兼容的 `APP_KEY` 与 `JWT_SECRET`（旧模板项目沿用 `AXON_*` 名称） |
| `version` / `--version` | 输出应用版本（含 `axon build --version` 注入值） |

更多生成器、子目录与注册约定见 [`docs/manual/cli-scaffold.md`](docs/manual/cli-scaffold.md)。

## 文档地图

| 文档 | 内容 |
|---|---|
| [`docs/manual/README.md`](docs/manual/README.md) | 使用手册总索引（路由 / 鉴权 / 队列 / cron / 存储 / 通用工具 / API 文档等） |
| [`docs/manual/getting-started.md`](docs/manual/getting-started.md) | 安装、创建项目、启动步骤、验证、常见问题 |
| [`docs/manual/project-structure.md`](docs/manual/project-structure.md) | 生成项目目录结构、请求链路、ServiceProvider、扩展位置 |
| [`docs/manual/configuration.md`](docs/manual/configuration.md) | 配置加载、类型化配置段与多文件合并、运行时覆盖、生产校验 |
| [`docs/manual/cli-scaffold.md`](docs/manual/cli-scaffold.md) | CLI、`new` / `make` / `build` 与脚手架生成规则 |
| [`docs/manual/api-docs.md`](docs/manual/api-docs.md) | 路由元数据、DTO schema 推导、OpenAPI 生成与 Scalar UI |
| [`docs/architecture/core-architecture.md`](docs/architecture/core-architecture.md) | 组合根、扁平装配、bootstrap、路由 / 响应 / 权限 / CLI |
| [`docs/architecture/framework-overview.md`](docs/architecture/framework-overview.md) | 框架总体设计、技术选型与配置总契约 |
| [`docs/architecture/scaffold.md`](docs/architecture/scaffold.md) | `axon new` / `make` 与生成项目模板设计 |
| [`docs/architecture/agent-guide.md`](docs/architecture/agent-guide.md) | AI Agent 指南生成（`AGENTS.md` / Skill） |
| [`docs/README.md`](docs/README.md) | 仓库全部文档索引（含设计、计划与评审快照） |

## 框架仓库验证

```bash
go build ./...
CGO_ENABLED=0 go build ./...
go vet ./...
go test ./...
go test -race ./...
./scripts/verify-release.sh   # 发布前全量验证：框架 + 生成项目 + 交叉构建 + serve 冒烟
```

需要真实外部依赖的集成测试在环境变量未设置时会明确 `SKIP` 并输出原因，不会伪造通过。

## 许可证

本项目采用 [MIT License](LICENSE)。
