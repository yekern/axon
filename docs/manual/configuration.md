# 配置说明

> 状态:已确认|日期:2026-12-17
> 关联代码:`config/`、`bootstrap/`、`app/configure.go`、`config.toml`
> 契约:[framework-overview.md](../architecture/framework-overview.md) §6、[config-system.md](../architecture/config-system.md)、[core-architecture.md](../architecture/core-architecture.md)
> 取代:无|被取代:无

本文是框架的**全局配置入口**：配置文件从哪来、如何覆盖、每个配置段负责什么、production 有哪些硬校验、多实例需要改哪些键。逐能力用法与 API 示例见 [README.md](README.md) 的能力手册；逐键完整契约见 [framework-overview.md](../architecture/framework-overview.md) §6。

## 1. 配置来源与优先级

> **统一加载管线（T84）**：内置 `config.Config` 与业务 `Section[T]` 现在共享同一份 `configSnapshot`——主 `config.toml` 只读取、规范化、动态 map key 校验和 `${VAR:-default}` / `${VAR}` 占位符展开一次，Section 复用该快照和同一 `.env`/环境变量隔离边界，并缓存同目录 `<section>.toml`/`config/<section>.toml` 读取结果。错误路径（显式路径缺失、非法 TOML、未知顶层 section、Section 重名/非法名、不支持的环境变量覆盖、动态 key 大写）保持兼容；`loadSections(path, specs)` 仅保留为内部兼容包装。两条配置的最终优先级仍是同一模型：
>
> - **内置 Config**：代码默认值 → `config.toml`（含 `${VAR:-default}` / `${VAR}` 展开）→ `.env`/进程环境（显式占位符变量 + `AXON_*` 自动映射）
> - **Section[T]**：`NewSection` 默认值 → `config.toml [section]` → 同目录 `<section>.toml`（或 `config/<section>.toml`）→ `${VAR:-default}` / `${VAR}` 展开 → `AXON_<SECTION>_*` 环境变量（字面值）→ 运行时 `Section.SetTemp` > `Section.Set`
> - `.env` 只在本次 `Load` 期间临时进入环境并精确恢复；并发 `Load` 通过互斥保护，每个返回的 `Config` 保留独立快照，Section 运行时覆盖互不串扰。

生成项目的配置由三层数据合并（低 → 高）：

1. **代码默认值**（`config/defaults.go`，所有 leaf key 都有默认值，保证 `AXON_*` 环境变量可被发现）
2. **`config.toml`**（固定 TOML 格式；默认路径 `./config.toml`，可用 `--config <path>` 指定；显式指定的文件不存在会启动报错，默认路径不存在时仅使用默认值/环境变量）
3. **`.env` / 进程环境变量**（启动时自动 `godotenv.Load()` 当前目录 `.env`，不覆盖已存在的进程环境变量；占位符按变量名读取，`AXON_*` 自动映射由 viper `AutomaticEnv` 读取）

**代码级覆盖**：`bootstrap.Options.Configure func(*config.Config) error` 在文件/环境加载之后执行，适合动态 `storage.disks` / `database.connections` / 环境逻辑；`app/configure.go` 即生成项目的 Configure 入口。production 的日志 preset 会在 Configure 之后基于最终 `app.env` 重新应用（显式设置过 `log.format`/`log.output` 的字段不会被覆盖）。

### 环境变量与占位符

生成项目推荐用**短名占位符**（类似 Laravel `config/*.php` 中的 `env('KEY', default)`）：TOML 定义键与默认值，环境变量提供部署值；`.env.example` 列出全部推荐短名。

- **`${VAR:-default}`**：`VAR` 非空时取环境变量，未设置或为空时取 `default`（默认值可包含任意字符，除 `}` 外）。
- **`${VAR}`**：直接取环境变量，未设置/为空时展开为空字符串（适合必填密钥）。
- 普通 `$` 或 `$VAR` 原样保留；占位符展开在 `.env` 加载后、`AXON_*` 覆盖前执行。进程环境变量优先于 `.env`，`.env` 不提交且生成项目 `.gitignore` 已忽略；`.env.example` 可提交。
- 生成模板常用短名：`APP_ENV`、`APP_URL`、`APP_KEY`、`SERVER_HOST`、`SERVER_PORT`、`DB_DRIVER`、`DB_DATABASE`、`DB_HOST`、`DB_PORT`、`DB_USERNAME`、`DB_PASSWORD`、`REDIS_ADDR`、`JWT_SECRET`、`LOG_LEVEL` 等，完整列表见生成项目 `.env.example`。
- 生成模板示例：
  ```toml
  [app]
  key = "${APP_KEY}"
  [server]
  port = "${SERVER_PORT:-8080}"
  [database.connections.main]
  driver = "${DB_DRIVER:-sqlite}"
  host = "${DB_HOST:-127.0.0.1}"
  [jwt.guards.default]
  secret = "${JWT_SECRET}"
  ```
- 新增动态项（额外数据库连接、存储盘、JWT guard）需**先在 TOML 声明表和目标字段**，再写占位符或 `AXON_*`；例如 `[jwt.guards.admin] secret = "${ADMIN_JWT_SECRET}"`（仅声明表但未写 `algo` 等字段时，`AXON_JWT_GUARDS_ADMIN_ALGO` 不会被自动映射发现；需写占位符字段才能覆盖）。
- `go run . key:generate` 按 `config.toml` 中 `app.key` 与默认 guard secret 的活跃占位符输出同名变量（新模板为 `APP_KEY=base64:...` / `JWT_SECRET=...`；旧模板或无法解析配置时回退 `AXON_APP_KEY` / `AXON_JWT_GUARDS_DEFAULT_SECRET`，也支持用户自定义占位符名）。命令会读取 `--config` 指定路径（默认 `./config.toml`）。

**自动 `AXON_*` 映射（兼容层）**：未使用占位符的键仍可被 `AXON_` + 配置路径大写、`.` 替换为 `_` 覆盖（`app.env` → `AXON_APP_ENV`、`server.port` → `AXON_SERVER_PORT`、`jwt.guards.default.secret` → `AXON_JWT_GUARDS_DEFAULT_SECRET`）；值按目标字段类型解析（bool/int/float/string/duration/list，数组逗号分隔）。内建默认键在 TOML 中被注释时仍可通过 `AXON_*` 覆盖（如 `AXON_LOG_FORMAT`）；未注册默认值的动态 map 字段必须先声明键（并写值/占位符）才会被发现——仅声明表而省略字段时 `AXON_*` 覆盖会被忽略；短占位符变量则只在对应占位符写进 `config.toml` 时生效。

**内置动态 map key 契约**：`database.connections.<name>`、`storage.disks.<name>`、`jwt.guards.<name>` 以及 `database.connections.<name>.params.<key>` 必须全小写且无首尾空白；TOML 中出现大写/混合大小写会在 `config.Load` 启动期明确报错，不会被 Viper 静默转成小写（业务项目应使用 `main` / `images` / `api` 等小写名）。自定义 Section 的嵌套 map 不由 Viper 处理，保留原始 key 大小写。

> 静态框架配置不是热替换的：`config.toml` / `.env` / 环境变量的结构性变更需要重启。业务配置段需要在线调整时使用同一段上的 `Section.Set` / `Section.SetTemp`（原子快照 + TTL，见下文「类型化业务配置段」），而不是重建整个 `Config`。

### 类型化业务配置段（`config/*.go` + 多文件合并）

框架内置段由 `config.Config` 强类型字段承载；业务自己的配置在生成项目 `config/*.go` 中定义结构体/默认值/校验并注册（模板已带 `config/payment.go` 示例）。**同一配置段可以分散在 Go 默认值、`config.toml` 的 `[payment]`、独立 `payment.toml` 和环境变量中，启动时合并为一份强类型值。**

1）`config/payment.go` 声明类型与默认值（`init()` 注册，`main.go` 已传 `ConfigSections: appconfig.Sections()`）：

```go
package config

import (
	"errors"
	"time"

	axonconfig "github.com/yekern/axon/config"
)

type Payment struct {
	Driver     string        `mapstructure:"driver"`
	AppID      string        `mapstructure:"app_id"`
	PrivateKey string        `mapstructure:"private_key"` // TOML 中写 "${PAYMENT_PRIVATE_KEY}"
	NotifyURL  string        `mapstructure:"notify_url"`
	Timeout    time.Duration `mapstructure:"timeout"`
	Enabled    bool          `mapstructure:"enabled"`
	Retry      PaymentRetry  `mapstructure:"retry"`
}

type PaymentRetry struct {
	Max       int `mapstructure:"max"`
	BackoffMS int `mapstructure:"backoff_ms"`
}

var PaymentSection = axonconfig.NewSection("payment", Payment{
	Driver: "log", Timeout: 10 * time.Second,
	Retry: PaymentRetry{Max: 3, BackoffMS: 200},
}).WithValidator(func(p Payment) error {
	if p.Enabled && (p.AppID == "" || p.PrivateKey == "") {
		return errors.New("payment.app_id and payment.private_key are required when enabled")
	}
	return nil
})

func init() { Register(PaymentSection) }
```

新增 `config/xxx.go` 时按同样模式 `NewSection` + `init(){ Register(...) }`，无需改框架 `Config` 结构或在 `config.toml` 声明模式。

2）值可以写在任意一层（低 → 高优先级）：

```toml
# config.toml（可选；只写需要覆盖的字段）
[payment]
driver = "alipay"
app_id = "from-config-toml"
timeout = "12s"
[payment.retry]
max = 4
```

```toml
# payment.toml（与 config.toml 同目录；不存在时会尝试 config/payment.toml）
# 两种写法都支持：顶层 key，或单个 [payment] 表
app_id = "from-payment-toml"
private_key = "${PAYMENT_PRIVATE_KEY}"
enabled = true

[retry]
max = 5
backoff_ms = 300
```

合并顺序（后者覆盖前者，嵌套表递归合并）：

1. `NewSection` 的 Go 默认值
2. `config.toml` 的 `[payment]`
3. 同目录 `payment.toml`（或 `config/payment.toml`）
4. `${VAR:-default}` / `${VAR}` 占位符展开 + `AXON_PAYMENT_*` 环境变量（如 `AXON_PAYMENT_DRIVER`、`AXON_PAYMENT_RETRY_MAX`）；短占位符同理（如 `${PAYMENT_DRIVER:-alipay}`、`${PAYMENT_PRIVATE_KEY}`）
5. 运行时 `PaymentSection.SetTemp` > `PaymentSection.Set`（可选，见下文）

`.env`（已 gitignore）或部署环境提供密钥：

```dotenv
PAYMENT_PRIVATE_KEY=-----BEGIN PRIVATE KEY-----...
```

3）业务代码强类型读取：

```go
pay, err := config.PaymentSection.Get(app.Config())
if err != nil {
	return err
}
// pay.Driver / pay.AppID / pay.PrivateKey / pay.Timeout ...
```

在 `ServiceProvider` 中构造支付客户端并注入 handler/service（不要做成全局可变单例）：

```go
payCfg, err := config.PaymentSection.Get(app.Config())
if err != nil {
	return err
}
client, err := payment.NewClient(payCfg)
if err != nil {
	return err
}
// 将 client 注入支付 handler/service
```

规则与校验：
- 字段使用 `mapstructure` tag（小写 snake_case）；decoder 严格校验未知 key（如 `privte_key` 启动报错），未经校验的 key 不会静默生效；确需保留额外字段可在结构体中用 `mapstructure:",remain"`。
- 段名必须小写 `[a-z][a-z0-9_]*`，不能与内置段重名/重复注册；`config.toml` 中出现未注册的顶层段（例如写了 `[payment]` 但没建 `config/payment.go`）启动直接报错。
- `config/payment.go` 的 validator 在启动加载/每次运行时覆盖时都会执行；校验失败不会替换当前值。
- `${VAR:-default}` / `${VAR}` 仅作用于 Go 默认值/TOML 字符串（`:-default` 在变量未设置或为空时生效；无默认值时展开为空；普通 `$`/`$VAR` 原样保留）；`AXON_*` 环境变量值按字面覆盖并按字段类型解码。
- Section 环境变量仅支持由 Go 默认值类型可发现的标量、切片/数组和嵌套 struct 路径（例如 `driver`、`retry.max`、`tags`）；**map 字段（包括空 map 与动态 key）不能被 `AXON_<SECTION>_*` 覆盖**。若进程环境中出现已注册 Section 前缀下无法匹配这些路径的 `AXON_<SECTION>_*` 变量，`config.Load` 会明确报错；动态 map 请写 `config.toml`/`<section>.toml` 或使用运行时 `Section.Set/SetTemp`。Section 嵌套 map 的 TOML key 保留原大小写。

4）运行时动态覆盖（同一类型化段，不需要额外配置框架）：

```go
// app.Config() 上的 Section 方法线程安全；适合功能开关/阈值/临时调试参数
pay, _ := config.PaymentSection.Get(app.Config())

// 持久运行时覆盖(进程内;不写回 TOML)
_ = config.PaymentSection.Set(app.Config(), pay)

// TTL 临时覆盖:到期自动回退到持久覆盖或合并后的静态配置
_ = config.PaymentSection.SetTemp(app.Config(), pay, 5*time.Minute)

// 监听该段的强类型变更(异步、按提交顺序、panic 隔离)
cancel, _ := config.PaymentSection.Watch(app.Config(), func(ch config.SectionChange[config.Payment]) {
	// ch.Old / ch.New / ch.OldSource / ch.NewSource (config|runtime|temp)
})
defer cancel()

// 清除运行时覆盖，回到启动时合并值
_ = config.PaymentSection.Reset(app.Config())
```

- 读取走 `atomic.Pointer` 不可变快照，无锁；写入互斥保护；临时覆盖到期由单 timer 自动清理并触发 watch；`Config.Close()` 在 serve 退出/启动失败清理时由 bootstrap 调用。
- 运行时覆盖是**进程内**的：多实例需要共享动态值时，由外部广播并在各实例调用同一段的 `Set`/`Reset`；静态框架配置（数据库/Redis/JWT/路由中间件等）仍是启动快照，结构性变更需重启/滚动发布。

### Viper Watch 与热重载说明

Viper 本身提供 `WatchConfig`/`OnConfigChange`，但框架当前**不启用整树 watch 热替换**：

- 框架内置组件（logger、DB、Redis、JWT、router 中间件、queue、cron 等）在 bootstrap 时按强类型配置构造；即使 Viper 重新读取 `config.toml`，也不会安全地重建这些资源。
- 直接把新配置写回共享 `Config` 会与请求并发读取产生 data race，并缺少重新校验/关闭旧资源/回滚能力；`.env`/环境变量变化也不会触发 Viper watch。
- 参考 `laravel-go-framework`：配置在启动时由环境/强类型结构体构造一次，运行期不替换整棵配置对象。本框架将"可在线变化"的能力收敛到类型化配置段的 `Set`/`SetTemp`/`Watch`，通过 atomic snapshot 保证稳定与性能。
- `config.toml`/`payment.toml` 的静态改动仍需要重启；如果未来需要"改文件自动更新业务段"，应单独实现候选文件解析 → 校验 → 仅对允许动态的段原子应用（而不是替换整棵 `Config`）。

## 2. 最小可运行配置

`axon new` 会生成完整注释版 `config.toml` 和随机密钥 `.env`。关键最小项：

```toml
[app]
name = "${APP_NAME:-demo}"
env = "${APP_ENV:-local}"                       # local | dev | production
key = "${APP_KEY}"                              # base64(32 bytes)，来自 .env；所有环境启动必填
timezone = "${APP_TIMEZONE:-UTC}"
id_strategy = "${APP_ID_STRATEGY:-snowflake}"   # snowflake | auto
snowflake_node = "${APP_SNOWFLAKE_NODE:-1}"     # 0..1023；多实例必须不同

[server]
host = "${SERVER_HOST:-0.0.0.0}"
port = "${SERVER_PORT:-8080}"

[database.connections.main]
driver = "${DB_DRIVER:-sqlite}"
database = "${DB_DATABASE:-storage/app.db}"
host = "${DB_HOST:-127.0.0.1}"                  # mysql/postgres 使用；sqlite 忽略
port = "${DB_PORT:-0}"                          # 0 = driver default (mysql 3306 / postgres 5432)
username = "${DB_USERNAME:-root}"
password = "${DB_PASSWORD:-}"

[redis]
addr = "${REDIS_ADDR:-127.0.0.1:6379}"          # 当前 bootstrap 启动会 Ping 校验

[jwt]
default = "${JWT_DEFAULT:-default}"

[jwt.guards.default]
secret = "${JWT_SECRET}"                        # 32+ 字节;来自 .env
```

## 3. 配置段总览

### 3.1 `[app]`

| 键 | 默认 | 说明 |
|---|---|---|
| `name` | `axon` | 应用名；日志/worker group/默认 tracer service_name 等使用 |
| `env` | `local` | `local` / `dev` / `production`；production 触发日志 preset 与安全校验 |
| `url` | `""` | 对外 base URL（URL 生成器、绝对 URL、签名 URL）；建议生产显式设置 |
| `key` | `""` | 加密主密钥，`base64:` + 32 字节；生成项目从 `${APP_KEY}` 注入；**所有环境启动必填** |
| `timezone` | `UTC` | 进程时区（启动时应用）；`cron.timezone` 为空时 cron 跟随它 |
| `id_strategy` | `snowflake` | `snowflake`（`database.Model` 雪花 ID）或 `auto`（数据库自增） |
| `snowflake_node` | `1` | 0..1023；**多实例必须唯一**（同一毫秒/节点会碰撞） |

### 3.2 `[server]`

| 键 | 默认 | 说明 |
|---|---|---|
| `host` / `port` | `0.0.0.0` / `8080` | HTTP 监听地址；port 0..65535 |
| `read_timeout` / `write_timeout` | `10` / `10` 秒 | `http.Server` 读写超时 |
| `read_header_timeout` | `5` 秒 | 读请求头超时 |
| `idle_timeout` | `60` 秒 | keep-alive 空闲超时 |
| `shutdown_timeout` | `10` 秒 | 优雅关闭等待时间；超时后强制关闭剩余连接 |
| `max_body_bytes` | `8388608` (8 MiB) | 请求体上限；已知 Content-Length 直接 413，未知长度用 `MaxBytesReader` 限读；`0` 关闭限制，负数启动报错 |
| `trusted_proxies` | 内网三段 CIDR | Gin 可信代理解析（`ClientIP`、`ratelimit.trust_proxy=true` 使用）；启动校验拒绝 `*`、`0.0.0.0/0`、`::/0` 等全网范围 |

### 3.3 `[database]` / `[database.connections.<name>]`

| 键 | 默认/取值 | 说明 |
|---|---|---|
| `database.default` | `main` | 默认连接名；必须存在于 `connections` |
| `driver` | `sqlite` / `mysql` / `postgres` | 每连接驱动；SQLite 需 CGO 构建（`axon build --cgo` 或 `CGO_ENABLED=1`），默认 `axon build` 为纯 Go |
| `database` | — | sqlite 为文件路径（自动建父目录）；MySQL/PG 为库名 |
| `host` / `port` | 驱动默认端口 | MySQL/PG 连接地址（框架拼接 DSN，不手写 DSN） |
| `username` / `password` | `""` | 数据库凭据 |
| `params` | map | 驱动额外参数（覆盖默认参数） |
| `max_open_conns` / `max_idle_conns` / `conn_max_lifetime` | 内置默认 | 连接池参数，按需调整（`conn_max_lifetime` 为秒） |
| `log_level` | 空（继承 `log.gorm_level`） | 单连接 GORM 日志级别 |

- bootstrap 启动时会做连通性校验（10s 超时）；失败即启动失败。
- `app.env=production` 禁用 `AutoMigrate`，表结构必须走 `go run . migrate`（`database/migrations/*.sql`）。
- 业务 CRUD 用 `database.Repository[T]`；复杂查询走 `repo.DB()`（见 [database.md](database.md)）。

### 3.4 `[redis]`

| 键 | 默认 | 说明 |
|---|---|---|
| `addr` | `127.0.0.1:6379` | Redis 地址；**当前 bootstrap 启动会 Ping 校验连通性** |
| `password` | `""` | Redis 密码 |
| `db` | `0` | DB 编号 |
| `pool_size` | `100` | go-redis 连接池大小 |

Redis 被 cache（redis 驱动）、queue（redis/rocketmq? 默认队列）、限流（redis 驱动）、分布式锁、WebSocket 跨实例 bus 复用。

### 3.5 `[cache]`

| 键 | 默认 | 说明 |
|---|---|---|
| `driver` | `memory` | `memory` / `redis` / `ristretto` / `database` |
| `default_ttl` | `5m` | 未显式传 TTL 时的默认过期时间 |
| `database.table` | `cache_entries` | database cache 表名（启动/迁移时校验表名与建表） |

- 多实例部署：`session`、`captcha`、JWT refresh/revoke、RBAC 权限缓存、分布式锁、cron leader 租约要求共享后端（`redis` 或 `database`）。
- `memory`/`ristretto` 仅单实例;production 下 `cache.driver=memory/ristretto` 启动直接失败,必须使用共享后端 `redis` 或 `database`(不提供隐式单机生产 opt-in)。
- `database` cache 非生产自动建表，生产需 `go run . migrate`。
- 能力细节见 [cache-redis-lock.md](cache-redis-lock.md)。

### 3.6 `[jwt]` / `[jwt.guards.<name>]`

| 键 | 默认 | 说明 |
|---|---|---|
| `jwt.default` | `default` | 未显式 `.Guard()` 时使用的守卫名 |
| `jwt.secret` | `""` | 简写：仅配置默认守卫时的密钥（与 `guards` 二选一；`guards` 非空时以 guards 为准） |
| `guards.<name>.secret` | — | 必填，≥32 字节 |
| `guards.<name>.algo` | `HS256` | `HS256` / `HS384` / `HS512` 白名单 |
| `guards.<name>.issuer` / `audience` | `axon` / `axon-app` | 签发/校验 issuer 与 audience |
| `guards.<name>.ttl` | `2h` | access token 有效期 |
| `guards.<name>.refresh_ttl` | `720h` | refresh token 有效期（存 cache） |

路由 `.Auth()` / `.AuthOptional()` / `.Guard("api")` 在 bootstrap 的 `validateRoutes` 阶段校验守卫名存在。详见 [auth.md](auth.md)。

### 3.7 `[log]`

| 键 | 默认 | 说明 |
|---|---|---|
| `level` | `info` | `debug`/`info`/`warn`/`error` |
| `format` | `console` | `console` / `json`；production 未显式设置时自动 `json` |
| `output` | `stdout` | `stdout` / `stderr` / `file` / `both`；production 未显式设置时自动 `file`（`docs:generate` 强制 stderr 以避免污染 JSON stdout） |
| `gorm_level` | `warn` | GORM 日志级别 |
| `slow_sql` | `200` | 慢 SQL 阈值（毫秒） |
| `file.path` | `./storage/logs/app.log` | 日志文件（`output=file/both` 时） |
| `file.max_size` / `max_age` / `max_backups` | `100` / `30` / `30` | 轮转：单文件 MB、保留天数、保留份数 |
| `file.daily` / `local_time` / `compress` | `true`/`true`/`true` | 按本地自然日轮转（午夜/跨天首次写入/重启次日首写均会归档并新建当前文件）、使用本地时间、gzip 压缩 |

日志脱敏（密码/token/手机号/SQL 参数）与 GORM 桥接见 [logger-tracing.md](logger-tracing.md)。

### 3.8 `[http_client]`

| 键 | 默认 | 说明 |
|---|---|---|
| `timeout` | `10` 秒 | 单次请求整体超时 |
| `connect_timeout` | `3` 秒 | 建连超时 |
| `retry` | `2` | 重试次数（幂等方法默认重试；`retry=0` 时 `R(ctx)` 的 `io.Reader` 不整体缓冲，保留流式上传） |
| `retry_wait` / `retry_max_wait` | `200ms` / `2s` | 指数退避起始/上限 |
| `max_idle_conns` / `max_idle_conns_per_host` | `100` / `10` | 连接池 |
| `skip_verify` | `false` | **仅测试用**；生产不要开启 TLS 校验跳过 |

详见 [httpclient.md](httpclient.md)。

### 3.9 `[queue]`

| 键 | 默认 | 说明 |
|---|---|---|
| `driver` | `redis` | `redis` / `database` / `sync` / `rocketmq` / `rabbitmq` / `nsq`；production 拒绝 `sync` 与缺少地址的 broker |
| `concurrency` | `10` | 每消费者并发度 |
| `retry_max` | `3` | 最大重试尝试（超过进 `<topic>.dlq`） |
| `redis.stream` / `redis.group` | `events` / `app-consumer` | Redis Streams 默认流与消费组 |
| `redis.stream_max_len` | `10000` | Redis Stream 每流 `MAXLEN` 保留上限（普通/重试/DLQ/延迟迁移统一限长；`<=0` 回退默认） |
| `database.table` | `queue_jobs` | database 队列表名（生产需 migrate） |
| `database.poll_interval` | `100ms` | database 队列表轮询间隔（单 poller + worker pool） |
| `rocketmq.endpoint` / `access_key` / `secret_key` / `producer_group` / `consumer_group` | `""` | RocketMQ 配置 |
| `rabbitmq.url` / `exchange` | `""` | RabbitMQ AMQP URL 与可选 exchange |
| `nsq.nsqd` / `nsq.lookupd` | `[]` | NSQ 直连 nsqd 地址与 lookupd（lookupd 仅 consumer 发现） |

- `WithDelay` 支持：redis/database/rocketmq/rabbitmq；NSQ/sync 返回 `ErrUnsupported`。
- 消费为 at-least-once，业务 handler 必须幂等。
- 详见 [queue.md](queue.md) 与 [worker.md](worker.md)。

### 3.10 `[cron]`

| 键 | 默认 | 说明 |
|---|---|---|
| `enabled` | `true` | 关闭后调度器不执行任何任务 |
| `timezone` | `""` | 空跟随 `app.timezone`；IANA 时区，非法启动报错 |
| `lock_ttl` | `60` 秒 | >0 启用跨周期 **leader 租约**；只有 leader 执行；租约每 TTL/3 续期，崩溃后最多 TTL 过期被其它实例接管；`Stop()` 释放 |

多实例防重条件：`app.env=production`、`cron.enabled=true`、`lock_ttl>0`、共享 `[cache] driver=redis` 或 `database`（同一后端地址/库/表）；`memory`/`ristretto` 生产启动直接报错。详见 [cron.md](cron.md)。

### 3.11 `[storage]` / `[storage.disks.<name>]`

| 键 | 默认/取值 | 说明 |
|---|---|---|
| `storage.default` | `local` | 默认磁盘名；必须出现在 `disks`（内置自动补 `local`） |
| `disks.<name>.driver` | `local` | `local` / `s3` / `oss` / `cos` / `obs` / `kodo` |
| `path` | `/storage` | local 磁盘的 URL 前缀（对象文件固定存 `./storage/objects` 目录） |
| `endpoint` / `region` / `bucket` | `""` | 云盘连接参数（s3 必填 endpoint/bucket） |
| `access_key` / `secret_key` | `""` | 云盘凭据（cos 兼容 `secret_id`）；**production 云盘必须有凭据** |
| `domain` | `""` | 自定义 CDN/绑定域名（统一去 scheme 后按 HTTPS 拼接） |
| `use_ssl` | `bool` | s3 用 HTTP/HTTPS；其它云盘恒 HTTPS |
| `acl` | `""` | oss/cos/obs 支持；s3 非空会返回不支持错误 |

- 本地/测试：oss/cos/obs/kodo 无凭据时退化为 memory mock；**s3 不退化 mock**，仍要求 endpoint/bucket，production 同样要求凭据。
- 详见 [storage.md](storage.md)。

### 3.12 `[session]` / `[cookie]`

| 段 | 键 | 默认 | 说明 |
|---|---|---|---|
| session | `cookie_name` | `axon_session` | 会话 cookie 名 |
| session | `ttl` | `7200` 秒 | 服务端会话 TTL（滑动续期） |
| session | `http_only` / `secure` / `same_site` | `true` / `false` / `lax` | Cookie 属性；`same_site=none` 必须 `secure=true` |
| session | `domain` / `path` | `""` / `/` | Cookie 域/路径 |
| cookie | `path` / `domain` | `/` / `""` | 业务 Cookie 默认属性 |
| cookie | `secure` / `http_only` / `same_site` | `false` / `true` / `lax` | 同上；`none` 必须 `secure=true` |
| cookie | `max_age` | `0` | 秒；0=会话 Cookie；负数启动报错 |

HTTPS 生产环境建议 `session.secure=true` 与 `cookie.secure=true`（`SameSite=None` 时强制）。详见 [session.md](session.md)、[cookie.md](cookie.md)。

### 3.13 `[csrf]`

| 键 | 默认 | 说明 |
|---|---|---|
| `enabled` | `true` | 关闭后不做 CSRF 校验（不推荐生产关闭） |
| `header_name` | `X-CSRF-Token` | 非表单请求读取的 header |
| `field_name` | `_csrf` | 表单字段名（query/form/multipart） |
| `safe_methods` | `GET`,`HEAD`,`OPTIONS`,`TRACE` | 安全方法跳过校验；Bearer 请求按设计豁免 |

详见 [csrf.md](csrf.md)。

### 3.14 `[cors]`

| 键 | 默认 | 说明 |
|---|---|---|
| `allowed_origins` | `[]` | 精确 origin 白名单；`*` 不能与 `allow_credentials=true` 并用（启动报错） |
| `allowed_methods` | `GET,POST,PUT,PATCH,DELETE,OPTIONS` | 预检允许方法 |
| `allowed_headers` | `Authorization,Content-Type` | 预检允许请求头 |
| `exposed_headers` | `[]` | 暴露给浏览器的响应头 |
| `allow_credentials` | `false` | 是否允许携带 Cookie/凭据 |
| `max_age` | `3600` 秒 | 预检缓存时间 |

### 3.15 `[ratelimit]`

| 键 | 默认 | 说明 |
|---|---|---|
| `enabled` | `true` | 开关 |
| `driver` | `memory` | `memory` / `redis`；多实例必须 `redis`（或由业务接受单机桶） |
| `requests` / `window` | `100` / `1m` | 固定窗口请求数与窗口（如 `30s`、`1m`）；非法值启动报错 |
| `key_by` | `ip` | `ip` / `user` / `ip+user` |
| `trust_proxy` | `false` | true 时用 Gin `ClientIP()`（受 `server.trusted_proxies` 约束）；false 只用 TCP RemoteAddr |

- `ip` 维度在 Session/CSRF 之前执行；`user`/`ip+user` 在鉴权后按身份计数，鉴权失败路径以 IP 回退桶计数（返回 401 前，连续失败 429）。
- 超过限制返回 429 + `Retry-After`；后端故障 fail-open。

### 3.16 `[i18n]` / `[view]` / `[vite]`

| 段 | 键 | 默认 | 说明 |
|---|---|---|---|
| i18n | `default` | `zh` | 默认语言 |
| i18n | `languages` | `["zh","en"]` | 加载 `<dir>/<lang>.toml`；缺文件/格式错启动失败 |
| i18n | `dir` | `./locales` | 语言包目录 |
| view | `dir` | `./views` | html/template 根目录；不存在时 view 能力为 nil |
| vite | `enabled` | `false` | 是否启用 Vite 资源标签 |
| vite | `public_dir` / `build_dir` / `hot_file` | `./public` / `build` / `hot` | 公共目录、构建产物子目录、开发 hot 文件 |

详见 [i18n.md](i18n.md)、[view-vite.md](view-vite.md)。

### 3.17 `[ws]`

| 键 | 默认 | 说明 |
|---|---|---|
| `path` | `/ws` | 文档/默认路径；实际以 `r.Upgrade(path)` 为准 |
| `handshake_timeout` | `10` 秒 | Upgrade 握手超时 |
| `heartbeat` | `30` 秒 | 服务端 ping 间隔 |
| `bus_enabled` | `true` | 使用 Redis pub/sub 做多实例广播；单实例可关；多实例需要共享 `[redis]` |
| `allowed_origins` | `[]` | 跨域 Origin 白名单；空=不限制（同源/无 Origin 始终允许） |

详见 [websocket.md](websocket.md)。

### 3.18 `[captcha]`

| 键 | 默认 | 说明 |
|---|---|---|
| `mode` | `image` | `image` / `behavior` |
| `type` | `digit` | image 类型：`digit`/`char`/`math`/`audio` |
| `length` / `width` / `height` | `4` / `120` / `40` | 图片验证码尺寸/长度 |
| `behavior_type` | `slide` | 行为验证码：`slide`/`drag`/`click`/`rotate` |
| `tolerance` | `5` | 行为验证容差 |
| `ttl` | `120` 秒 | 验证码有效期 |

验证码存储跟随 `[cache]`；多实例必须共享 cache。详见 [captcha.md](captcha.md)。

### 3.19 `[sms]` / `[mail]`

| 段 | 键 | 默认 | 说明 |
|---|---|---|---|
| sms | `driver` | `log` | `log` / `aliyun` / `tencent` / `huawei`；production 拒绝 `log` |
| sms | `default_sign` | `""` | 默认签名；请求/厂商配置可覆盖 |
| sms.aliyun | `access_key_id`, `access_secret`, `endpoint`, `sign_name` | — | 阿里云短信 |
| sms.tencent | `secret_id`, `secret_key`, `region`, `sdk_app_id`, `sign_name` | — | 腾讯云短信 |
| sms.huawei | `access_key`, `secret_key`, `region`, `endpoint`, `sign_id`, `sender` | — | 华为云短信 |
| mail | `driver` | `log` | `log` / `smtp` / `aliyun` / `tencent` / `sendcloud`；production 拒绝 `log` |
| mail | `from` | `""` | 默认发件人（请求未指定时） |
| mail.smtp | `host`, `port`(0 自动: ssl→465, 否则 587), `username`, `password`, `ssl` | — | SMTP（465 隐式 TLS / 587 STARTTLS） |
| mail.aliyun | `access_key_id`, `access_secret`, `endpoint`, `account_name` | — | 阿里云 DirectMail（不支持 Cc/内联附件） |
| mail.tencent | `secret_id`, `secret_key`, `region`, `from_email` | — | 腾讯云 SES |
| mail.sendcloud | `api_user`, `api_key`, `from` | — | SendCloud HTTP API |

- 本地默认 `log` 驱动只写日志；production 启动会被拒绝。
- 邮件 Subject/地址/自定义 Header/附件文件名含 CR/LF 会被 `validateMessage` 拒绝（防头注入）。详见 [mail.md](mail.md)、[sms.md](sms.md)。

### 3.20 `[tracing]`

| 键 | 默认 | 说明 |
|---|---|---|
| `enabled` | `false` | 启用 OpenTelemetry OTLP gRPC tracing |
| `endpoint` | `localhost:4317` | OTLP collector 地址 |
| `service_name` | `""` | 空则用 `app.name` |
| `sample_ratio` | `0.1` | 采样率 0..1 |

详见 [logger-tracing.md](logger-tracing.md)。

### 3.21 `[api_docs]`

| 键 | 默认 | 说明 |
|---|---|---|
| `enabled` | `false` | 启用 OpenAPI JSON + Scalar UI;生成项目本地模板开启,生产建议关闭或网关保护 |
| `path` | `/docs` | Scalar UI 路由;启用 `ui=scalar` 时必须以 `/` 开头且与 `spec_path` 不同 |
| `spec_path` | `/openapi.json` | OpenAPI 3.0.3 JSON 路由;必须以 `/` 开头且不含空白 |
| `ui` | `scalar` | `scalar`(Scalar standalone 页面)或 `none`(只暴露 spec) |
| `scalar_js_url` | pinned jsDelivr URL(`@scalar/api-reference@1.88.2`) | Scalar standalone JS 地址;生产/离线建议下载到 `public/` 并设为站内路径如 `/scalar/standalone.js` |
| `title` / `description` | `""` | `title` 空时使用 `<app.name> API`;`description` 写入 OpenAPI info |
- 两个路由为 raw 路由,不经过 Session/CSRF/限流;生产开启时框架输出 warning(不拒绝启动),请确保反向代理/网关保护或关闭 `enabled`。
- 启动校验:路径/URL 格式、`ui` 取值、`path != spec_path`;路由冲突由 `validateRoutes` 报错。详见 [api-docs.md](api-docs.md) 与 [../architecture/api-docs.md](../architecture/api-docs.md)。

## 4. 生产安全校验清单

`app.env=production` 时框架启动期执行以下检查/行为（失败即拒绝启动）：

| 项 | 行为 |
|---|---|
| 日志 preset | 未显式设置 `log.format`/`log.output` 时自动 `json` + `file`（文件轮转） |
| `app.key` | 必填且为有效 32 字节 base64 密钥（`crypt.NewCipher` 校验） |
| 数据库迁移 | 禁用 `AutoMigrate`；表结构必须走版本化 `migrate` |
| `sms.driver` / `mail.driver` | 禁止 `log` |
| `session.secure` / `cookie.secure` | 生产必须为 `true` |
| `session.same_site=none` / `cookie.same_site=none` | 必须 `secure=true` |
| `csrf.enabled` / `csrf.safe_methods` | `enabled` 必须为 `true`;生产拒绝 `safe_methods` 包含非 `GET/HEAD/OPTIONS/TRACE` 的方法（忽略大小写与首尾空白） |
| `http_client.skip_verify` | 生产必须为 `false`,跳过 TLS 证书校验会拒绝启动 |
| CORS | `allowed_origins=["*"]` 与 `allow_credentials=true` 不能同时出现 |
| cache | production 要求 cache 实现 `cache.DistributedLockStore`（`redis` 或 `database`）；`memory`/`ristretto` 直接拒绝启动（不仅告警） |
| cron 锁 | `cron.enabled=true && lock_ttl>0` 要求 cache 实现 `cache.DistributedLockStore`（`redis` 或 `database`），`memory`/`ristretto` 启动失败 |
| queue | `driver=sync` 拒绝；`rocketmq` 需 endpoint；`rabbitmq` 需 url；`nsq` 需 nsqd |
| storage | `oss/cos/obs/kodo/s3` 磁盘必须有 `access_key` + `secret_key`（cos 可用 `secret_id`） |
| api_docs | 生产 `api_docs.enabled=true` 直接拒绝启动（仅 local/dev 可用） |
| 其他配置校验 | `app.env` 合法值、`snowflake_node` 0..1023、`server.port` 0..65535、`max_body_bytes>=0`、`cookie.max_age>=0`、`cron.timezone` 合法等 |

生产部署基线（部分项已由 production 启动校验强制，见各条说明）：

- HTTPS 下设置 `session.secure=true`、`cookie.secure=true`（`production` 启动校验强制要求），并配置正确的 `app.url` 与 `server.trusted_proxies`；生产环境需保持 `api_docs.enabled=false`。
- `http_client.skip_verify` 保持 `false`（production 启动校验强制拒绝 `true`）；`csrf.enabled=true` 且 `csrf.safe_methods` 只包含 `GET/HEAD/OPTIONS/TRACE`。
- 不要把 `.env` 提交到仓库；定期轮换密钥时在 `config.toml` 启用 `previous_key = "${APP_PREVIOUS_KEY}"` / `previous_keys = "${APP_PREVIOUS_KEYS:-}"`（或使用兼容自动映射 `AXON_APP_PREVIOUS_KEY` / `AXON_APP_PREVIOUS_KEYS`）保留旧密钥解密历史密文。
- 数据库迁移、cloud 凭据、日志输出路径由部署配置注入（环境变量/secret manager）。

## 5. 多实例部署配置清单

两台及以上机器部署同一应用时：

1. **共享缓存**：`[cache] driver="redis"`（同一 Redis `addr`/`db`）或 `"database"`（同一数据库/表）；`memory`/`ristretto` 每进程独立，production 启动直接拒绝，单机生产也必须使用共享后端（未来如需单机显式 opt-in 另行设计）。
2. **限流**：`[ratelimit] driver="redis"`（需要全局配额时）。
3. **队列**：共享 `redis` / `database` / 真实 broker；每个实例 `go run . worker` 竞争消费同一 group；业务 handler 幂等。
4. **cron**：`enabled=true`、`lock_ttl>0`（默认 60 秒）配合共享 cache，任务按 `cron:lock:<name>` leader 租约只由一个实例执行；`Stop()` 释放、崩溃最多 `lock_ttl` 后接管。
5. **WebSocket 广播**：`[ws] bus_enabled=true` 复用共享 `[redis]`。
6. **ID**：`app.snowflake_node` 每实例唯一（0..1023）；或使用 `id_strategy="auto"`。
7. **文件**：local 磁盘只存在本机；多实例共享上传请用 s3/oss/cos/obs/kodo 或共享 NFS。
8. **静态文件**：各实例 public/ 内容一致；Vite 构建产物需随发布同步。
9. **配置**：每实例注入同一套配置与密钥，除 `snowflake_node` 外保持一致；`app.url` 指向负载均衡外网地址。

## 6. 常见配置问题

| 问题 | 处理 |
|---|---|
| 改了 `.env` 不生效 | 进程环境变量优先于 `.env`；检查是否已有同名短占位符变量（对应 `${...}` 须写在 `config.toml` 中）或 `AXON_*`（内建默认键即使注释也可覆盖；未注册的动态字段需先在 TOML 声明键）；重启进程 |
| `AXON_JWT_SECRET` 不生效 | 简写 `jwt.secret` 仅在未配置 `guards` 时使用；默认守卫名由 `jwt.default` 决定（默认 `default`），生成项目用 `${JWT_SECRET}`（旧项目兼容 `AXON_JWT_GUARDS_DEFAULT_SECRET`） |
| `DB_HOST` 等数据库连接环境变量不生效 | 生成模板已声明 `[database.connections.main]` 全部常用字段；额外连接/params 等动态 map 必须先在 TOML 声明表和目标字段，再使用占位符或 `AXON_*`；注释掉的动态键不算已声明 |
| 配置里写了 `[database.connections.Main]` / `[storage.disks.Images]` / `[jwt.guards.Admin]` 启动报错 | 内置动态 map key 必须小写；框架拒绝静默小写化，改为 `main` / `images` / `admin` |
| Section 的 `AXON_<SECTION>_...` 覆盖报错 | 环境变量只支持 Go 默认值可发现的标量/struct/slice 路径；map/动态 key 用 TOML 文件或 `Section.Set/SetTemp` |
| Redis 连不上导致启动失败 | 当前 bootstrap 启动会 Ping Redis；先启动 Redis 或修正 `[redis] addr` |
| production 启动报 process-local cache / cron distributed lock | `[cache]` 改为 `redis` 或 `database`（共享后端），不要用 `memory`/`ristretto` |
| 需要不同环境配置 | 维护环境变量/secret 或 `--config config.prod.toml`；默认值 + TOML + env 三层合并 |

逐键完整契约与所有字段见 [framework-overview.md](../architecture/framework-overview.md) §6 与 [bootstrap-config.md](bootstrap-config.md)；能力使用方式见 [README.md](README.md)。
