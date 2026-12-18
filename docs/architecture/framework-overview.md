# Axon 框架脚手架 · 总览

> 状态：已确认｜日期：2026-12-16
> 关联代码：`go.mod`（module `github.com/yekern/axon`，Go 1.27.3）
> 取代：无｜被取代：无

## 1. 背景与目标

在 gin/gorm/viper/cobra 等三方库之上做「二次组合封装」，形成一套自有框架 `axon`，让后续业务项目 `import "github.com/yekern/axon"` 后能以统一的方式获得：配置加载、日志、ORM、缓存、鉴权、权限校验、WebSocket、CLI 与生命周期管理，而不必在每个项目里重复拼装。

三个必须解决的痛点：

1. **gin 的路由与上下文无法承载权限管理**：`*gin.Context` 是无类型的通用载体，路由注册只有「method + path + handler」，没有鉴权模式、权限码、限流等元数据，也没有可内省的权限清单。
2. **装配逻辑散落**：各组件的初始化顺序、依赖关系、单例生命周期没有统一入口，导致每个项目各写一套 `init`。
3. **缺少贯穿全程的载体**：请求级要拿到配置/日志/用户/服务，进程级要拿到 DB/Cache/JWT 管理器，没有统一的组合根。

目标：产出**框架库** + **脚手架生成器**两部分：

- 框架库：提供 `Application`（组合根）、`Context`（请求级封装）、`Router`（带元数据的路由）、`Application`（扁平字段装配）、`bootstrap`（生命周期）五大支柱；
- 脚手架生成器：`axon new <module>` 从内嵌模板生成标准业务项目骨架（Q-1 已确认），生成的项目 import 框架库即可开写业务。

## 2. 非目标

- **不做编译期代码生成**（不用 `go:generate`/wire 之类在编译期生成业务代码）；`axon new` 只做一次性模板生成。
- **不用 Wire / dig / fx**：DI 全部手动，装配只做「顺序构造 + SetXxx 写入」，不做编译期图生成。
- **不重写 gin**：保留 `*gin.Context` 全部能力（Next/Abort/JSON/Param/文件上传…），框架 Context 只是在其上叠加类型化能力。
- **不绑定具体权限模型**：只提供可插拔的 `Authorizer` 接口与内置实现（RBAC + 缓存），权限来源可换。
- **不实现业务 ORM 模型/迁移内容**：只提供 gorm 的装配、连接池、zap 日志桥接、迁移命令骨架。
- **不做内置 TLS 终止**：HTTPS 由反向代理/CDN 终结，框架默认只监听 HTTP；确需直连 TLS 时后续补 `server.tls` 配置（首版后置）。

## 3. 技术选型

| 组件 | 选用包 | 用途 |
|---|---|---|
| HTTP | `github.com/gin-gonic/gin` | 引擎 + 路由底层 |
| ORM | `gorm.io/gorm` + `gorm.io/driver/{mysql,postgres,sqlite}` | 数据访问 |
| 配置 | `github.com/spf13/viper` | TOML 文件 + 环境变量 + 默认值 |
| 鉴权 | `github.com/golang-jwt/jwt/v5` | JWT 签发/校验（`dgrijalva/jwt-go` 已弃用） |
| 缓存 | 自有 `cache.CacheInterface` | 缓存抽象，内置 memory/redis/ristretto/database 后端 |
| Redis | `github.com/redis/go-redis/v9` | 缓存/队列/会话后端 |
| 日志 | `go.uber.org/zap` | 结构化日志 |
| 日志轮转 | `gopkg.in/natefinch/lumberjack.v2` | 按大小/保留天数/备份 + 按本地自然日分割（定时器 + 跨天写入检测） |
| CLI | `github.com/spf13/cobra` | 命令入口（serve/migrate/…） |
| WebSocket | `github.com/gorilla/websocket` | 长连接 |
| 文件存储 | 自有 `Storage` 接口 + 多驱动 | 本地 / S3 / OSS / COS / OBS / Kodo |
| 消息队列 | 自有 `Queue` 接口 + 多驱动 | Redis Streams / RocketMQ / RabbitMQ / NSQ |
| 事件系统 | 自研 `Dispatcher` | 进程内事件 + 队列桥接 |
| 加解密 | `golang.org/x/crypto`（AES-GCM/bcrypt） | 应用密钥 + 敏感字段加密 + 密码哈希（独立于 app.key） |
| 本地化 | `github.com/nicksnyder/go-i18n/v2` | 多语言消息 |
| 定时任务 | `github.com/robfig/cron/v3` | cron 调度 + 分布式锁 |
| 通用工具 | 自有 `util` 包（仅标准库） | 字符串/切片/日期/数字/参数转换，零外部依赖 |
| 数据填充 | `github.com/brianvoe/gofakeit/v7` | 测试假数据（直接引用，不封装） |
| 雪花 ID | `github.com/bwmarrin/snowflake` | 分布式主键（`database.Model` 默认 ID） |
| HTTP 客户端 | `github.com/go-resty/resty/v2` | 出站 HTTP（默认超时/重试/日志/request-id） |
| 测试工具 | 标准库 `testing` + `net/http/httptest` + 自有 `testutil` | HTTP/DB 测试 harness;不强制 mock 库（优先接口 fake,业务可按需引入 testify） |
| 验证码 | `base64Captcha` + `go-captcha` | 图片（数字/算术）+ 行为式（滑动/点选/旋转） |
| 短信 | 自有 `Sender` 接口 + 驱动接口注入 | 阿里云 / 腾讯云 / 华为云 / log |
| 邮件 | 自有 `Mailer` 接口 + 驱动接口注入 | SMTP / 阿里云 / 腾讯云 / SendCloud / log |
| 表单验证 | `go-playground/validator/v10` | 结构体 tag 校验 + i18n 错误消息 |
| 会话 | 自研 `Session` + `cache` 后端 | 服务端会话，cookie 只放不透明 ID |
| CSRF | 自研 `CSRF` 中间件 | 同步令牌，存 session，恒定时间比较 |
| 业务 Cookie | `cookie.Manager` + `[cookie]` 默认配置 | raw / HMAC 签名 / AES-GCM 加密业务 cookie；不改 session cookie |

## 4. 组件全景（索引）

| 能力 | 设计文档 | 决策 |
|---|---|---|
| 核心骨架（组合根 / 扁平装配 / bootstrap / Context 路由 / 统一响应 / CLI） | [core-architecture.md](core-architecture.md) | Q-3 / Q-5 / Q-23 / Q-29 |
| 鉴权与权限（JWT/RBAC/Policy） | [auth.md](auth.md) | Q-2 / Q-31 |
| 全局中间件（CORS / 限流 / 健康检查 / 装配顺序） | [middleware.md](middleware.md) | — |
| 数据访问（gorm 二次封装/多数据源/redis/迁移） | [database.md](database.md) | Q-24 / Q-25 |
| 脚手架生成器（`axon new` + `axon make`） | [scaffold.md](scaffold.md) | Q-1 / Q-21 / Q-37 / Q-38 / Q-39 / Q-40 / Q-41 |
| 缓存（`cache` 抽象 + 多后端） | [cache.md](cache.md) | — |
| HTTP 客户端（resty 封装） | [httpclient.md](httpclient.md) | Q-26 |
| 测试（testutil） | [testing.md](testing.md) | Q-27 |
| 视图渲染（html/template） | [view.md](view.md) | Q-28 |
| Vite 资产管线（可选） | [vite.md](vite.md) | Q-30 |
| 分布式锁 | [lock.md](lock.md) | Q-32 |
| 通知（多通道） | [notification.md](notification.md) | Q-33 |
| 追踪（OTel） | [tracing.md](tracing.md) | Q-34 |
| 业务 Cookie（签名/加密） | [cookie.md](cookie.md) | Q-35 |
| 能力使用手册(配置/用法/示例) | [manual/README.md](../manual/README.md) | 按能力拆分多篇文档,覆盖全部能力 |
| 日志（gorm/gin 适配 + 轮转） | [logger.md](logger.md) | Q-8 |
| 文件存储（6 驱动） | [storage.md](storage.md) | Q-7 |
| 消息队列（6 驱动：redis/database/sync/rocketmq/rabbitmq/nsq） | [queue.md](queue.md) | Q-9 |
| 事件系统 | [event.md](event.md) | Q-10 |
| 加解密（应用密钥） | [crypt.md](crypt.md) | Q-11 |
| 本地化 | [i18n.md](i18n.md) | Q-12 |
| 表单验证 | [validate.md](validate.md) | Q-18 |
| 验证码（image + behavior） | [captcha.md](captcha.md) | Q-15 |
| 短信 | [sms.md](sms.md) | Q-16 |
| 邮件 | [mail.md](mail.md) | Q-17 |
| 会话 + CSRF | [session.md](session.md) | Q-19 / Q-20 |
| 定时任务 | [cron.md](cron.md) | Q-13 |
| WebSocket | [websocket.md](websocket.md) | Q-4 |
| 通用工具（util） | [utils.md](utils.md) | Q-14 |
| API 文档（OpenAPI 3 + Scalar UI） | [api-docs.md](api-docs.md) | Q-42 |
| 配置系统（类型化配置段 + 多文件合并 + 运行时覆盖） | [config-system.md](config-system.md) | Q-43 |
| 工厂 + 数据填充（factory/faker/seeder） | [factory.md](factory.md) | Q-22 |

## 5. 通用工具（util）

框架内置 `github.com/yekern/axon/util`（**仅标准库、零外部依赖**），提供 Web 项目高频的纯函数工具，详见 [utils.md](utils.md)：

- **类型转换**（`convert.go`）：`ToString`/`ToInt`/`ToInt64`/`ToUint`/`ToUint64`/`ToFloat64`/`ToBool` 及 `ToIntDefault`/`ToInt64Default`/`ToFloat64Default`/`ToBoolDefault`，适合 query/form/JSON 参数；带溢出/非法值检查。
- **字符串**（`string.go`）：`IsBlank`/`Default`/`Truncate`/`SplitAndTrim`/`JoinNonEmpty`/`HasAnyPrefix`/`HasAnySuffix`/`ContainsAny`/`ReverseString`/`ToSnakeCase`/`ToPascalCase`/`ToCamelCase`/`ToKebabCase`。
- **切片**（`slice.go`）：泛型 `Contains`/`IndexOf`/`Unique`/`Filter`/`Map`/`Reduce`/`Reverse`/`Chunk`/`Concat`/`Difference`/`Intersection`/`Any`/`All`/`Find`。
- **日期时间**（`datetime.go`）：`FormatDate`/`FormatDateTime`/`Format`/`ParseDate`/`ParseDateTime`/`ParseLayout`/`StartOfDay`/`EndOfDay`/`StartOfMonth`/`EndOfMonth`/`IsSameDay`/`DaysBetween`/`AddDays`/Unix 秒毫秒互转。
- **数字**（`number.go`）：泛型 `Clamp`/`Round`/`Floor`/`Ceil`/`FormatFloat`/`FormatThousands`/`Divide`。

边界：`support/` 只放跨包共享值类型/context key；`util` 不替代 [crypt.md](crypt.md)（app.key/HMAC/哈希/GORM `Encrypted`）、[queue.md](queue.md) 的重试/死信语义或 [event.md](event.md) worker pool（panic 恢复）。生成项目 `go.mod` 不再引入 lancet；`examples/utils.go` 展示用法，脚手架命名转换复用 `util.ToSnakeCase`/`util.ToPascalCase`。

## 5.1 默认与可选依赖、最小 API 运行时（T83）

- **最小 API 运行时**：新增 `github.com/yekern/axon/minimal`，只依赖 `config` + `logger` + `gin` + 标准库，提供 `minimal.New(Options)`、`App.Handler()`、`App.Engine()`、`App.Run(ctx)` 与 `minimal.Run(Options)`（SIGINT/SIGTERM 优雅关闭）。它不装配 Redis、JWT、i18n、数据库驱动、Storage/Queue/Mail/SMS 或云 SDK；适合纯 JSON API/健康检查服务。完整能力仍由 `bootstrap` 装配。
- **云/外部 Broker SDK 受控构建标签(T99)**：`-tags axon_core` 排除可选云存储（s3/oss/cos/obs/kodo）、云短信（aliyun/tencent/huawei）、云邮件（aliyun/tencent/sendcloud）以及 RocketMQ/RabbitMQ/NSQ 队列驱动；保留 core 驱动（storage local、sms/mail log(+smtp)、queue redis/database/sync）。可选驱动按文件独立构建：`axon_s3`/`axon_oss`/`axon_cos`/`axon_obs`/`axon_kodo`、`axon_sms_*`、`axon_mail_*`、`axon_rocketmq`/`axon_rabbitmq`/`axon_nsq` 可与 `axon_core` 组合启用（或默认完整构建用 `axon_no_<driver>` 剔除）；各驱动构造器（如 `filesystem.S3Driver()`、`sms.AliyunDriver()`、`queue.NSQDriver()`）可显式注入 `bootstrap.Options.*Drivers`。默认构建（不传 tag）保持完整内置驱动与既有行为；`scripts/verify-driver-tags.sh` 验证矩阵。
- **按配置按需装配（serve/完整 bootstrap）**：`[redis] enabled`、`[jwt] enabled`、`[i18n] enabled`、`[ws] enabled`、`[queue] enabled` 默认均为 true（`*bool`，Go 结构体零值 nil 也按 true 处理）；显式 `false` 时对应客户端/管理器/探针不初始化（如关闭 Redis+queue+ws 后无需 Redis 可用）。`[cron] enabled`、`[tracing] enabled`、`[ratelimit] enabled` 等既有开关继续生效；依赖被关闭组件的路由/调用会明确失败，不会静默降级。
- **度量（T99 更新）**：`scripts/measure-minimal.sh` 可复现依赖图/二进制对比，执行 core tag 驱动测试并展示分域 full/core 依赖图与 selected 标签样本。当前环境实测（macOS arm64，Go 1.27.4）：`minimal` 包依赖 382，根包 826，`cmd` 全量 993，`cmd -tags axon_core` 740，selected 标签 `axon_core,axon_s3,axon_sms_aliyun,axon_mail_aliyun,axon_nsq` 为 809（cloud matches 25）；域内 full/core：filesystem 420/250、sms 352/277、mail 346/298、queue 355/320；`cmd` 全量 cloud/broker matches 178，core 为 0；二进制 `axon` CLI 全量 109,511,394 bytes、selected drivers 96,505,458 bytes、`examples/minimal` 22,298,338 bytes。数字随平台/依赖版本变化。
- **包边界治理基线(T108)**:`scripts/measure-packages.sh` 输出全仓 package/文件/函数/依赖度量;根包 `package_boundaries_test.go` 固化内部包反向依赖、核心能力不依赖 bootstrap、axon_core 无云 SDK、生产文件/函数规模基线门禁;详细基线与 T108-T122 迁移顺序见 [package-boundaries.md](package-boundaries.md)。
- **生成项目(T94)**:`axon new` 默认仍使用完整 `bootstrap`;`axon new --minimal` 生成基于 `minimal` 包的最小 API 模板（独立 `go.mod`/`config.toml`/`README.md`，不引入 Redis/JWT/i18n/云 SDK）。核心-only 构建可在生成项目执行 `go mod tidy -tags axon_core && go build -tags axon_core ./...`;core tag 下 `filesystem`/`sms`/`mail`/`queue` 保留真实核心驱动测试（local storage/log sms/log mail/sync queue），云/外部 broker 驱动继续通过 `-tags axon_core` 排除或通过 `bootstrap.Options.*Drivers` 注入。
- **Bootstrap 拆分收口(T101-T107)**:公共 `bootstrap` 已薄化为 facade(生产代码 105 行),实现位于 `bootstrap/options` 与 `bootstrap/internal/{runtime,configcheck,routerwire,assemble,bootflow,cli,reencrypt}`;`bootstrap/deps_test.go` 固化反向 import 与文件/函数规模门禁,详见 [bootstrap.md](bootstrap.md)。

## 6. 配置契约

- **统一配置加载管线（T84）**：`config.Load` 先创建一份不可共享的 `configSnapshot`（主 TOML 的规范化 raw、`${VAR:-default}` / `${VAR}` 展开副本和后续 section 文件缓存）；内置 `Config` 经 Viper 从该快照解码，`Section[T]` 经 `loadSectionsFromSnapshot` 复用同一快照与动态 key/未知 section 校验。优先级保持内置 `defaults → TOML → env（显式占位符 + AXON_* 自动映射）`、Section `defaults → [section] → section.toml → 占位符展开 → AXON_<SECTION>_* → runtime Set/SetTemp`；`.env` 临时注入/恢复与并发 Load 互斥不变。生成项目模板推荐短名占位符（如 `${DB_HOST:-127.0.0.1}`、`${APP_KEY}`），短名列表见 `.env.example`。

顶层 `Config` 结构（各子结构字段语义见对应能力文档）：

```go
type Config struct {
    App      AppConfig      `mapstructure:"app"`
    Server   ServerConfig   `mapstructure:"server"`    // host/port/read-timeout/write-timeout
    Database DatabaseConfig `mapstructure:"database"`  // default + connections.*（多数据源，database.md）
    Redis    RedisConfig    `mapstructure:"redis"`     // addr/password/db/pool-size
    HttpClient HttpClientConfig `mapstructure:"http_client"` // timeout/retry/连接池（httpclient.md）
    Cache    CacheConfig    `mapstructure:"cache"`     // driver: memory|redis|ristretto, default-ttl
    JWT      JWTConfig      `mapstructure:"jwt"`       // secret/algo/issuer/audience/ttl/refresh_ttl（auth.md）
    Log      LogConfig      `mapstructure:"log"`       // level/format/output + 轮转（logger.md）
    WS       WSConfig       `mapstructure:"ws"`        // path/handshake-timeout/heartbeat/bus（websocket.md）
    Storage  StorageConfig  `mapstructure:"storage"`   // default + disks.*（storage.md）
    Queue    QueueConfig    `mapstructure:"queue"`     // driver + 各后端连接（queue.md）
    I18n     I18nConfig     `mapstructure:"i18n"`      // default/languages/dir（i18n.md）
    Cron     CronConfig     `mapstructure:"cron"`      // enabled/timezone（cron.md）
    Captcha  CaptchaConfig  `mapstructure:"captcha"`   // type/length/width/height/ttl（captcha.md）
    Sms      SmsConfig      `mapstructure:"sms"`       // driver + 各厂商配置（sms.md）
    Mail     MailConfig     `mapstructure:"mail"`      // driver + 各后端配置（mail.md）
    Session  SessionConfig  `mapstructure:"session"`   // cookie/ttl/secure/same_site（session.md）
    Cookie   CookieConfig   `mapstructure:"cookie"`    // path/domain/secure/http_only/same_site/max_age（cookie.md）
    View     ViewConfig     `mapstructure:"view"`      // dir（view.md）
    Vite     ViteConfig     `mapstructure:"vite"`      // enabled/public_dir/build_dir/hot_file（vite.md）
    Tracing  TracingConfig  `mapstructure:"tracing"`   // enabled/endpoint/sample_ratio（tracing.md）
    Csrf     CsrfConfig     `mapstructure:"csrf"`      // header/field/safe_methods（session.md）
    Cors      CorsConfig      `mapstructure:"cors"`      // allowed_origins/methods/headers（middleware.md §2）
    RateLimit RateLimitConfig `mapstructure:"ratelimit"` // driver/requests/window（middleware.md §3）
    APIDocs   APIDocsConfig   `mapstructure:"api_docs"` // OpenAPI/Scalar（api-docs.md）
}
// 业务配置段由生成项目 config/*.go 中的 config.Section[T] 注册，经
// bootstrap.Options.ConfigSections 传入；不放进固定 Config 结构体。

type AppConfig struct {
    Name     string `mapstructure:"name"`
    Env      string `mapstructure:"env"`      // local|dev|production
    URL      string `mapstructure:"url"`      // 对外 base URL，生成绝对/签名 URL 用（core-architecture.md §4）
    Key      string `mapstructure:"key"`      // 应用密钥（唯一必需），base64 32 字节，key:generate 生成
    Timezone string `mapstructure:"timezone"`    // 全局时区，默认 UTC；保存到 Application.Location()，cron 空时区缺省继承，DB scope/NowFunc 使用
    IDStrategy string `mapstructure:"id_strategy"` // snowflake|auto（database.Model 主键策略，默认 snowflake；uuid 用 UUIDModel）
    SnowflakeNode int64 `mapstructure:"snowflake_node"` // 雪花节点号 0..1023（默认 1；多实例必须各自不同）
}

type CookieConfig struct {
    Path     string `mapstructure:"path"`      // 默认 "/"
    Domain   string `mapstructure:"domain"`
    Secure   bool   `mapstructure:"secure"`
    HttpOnly bool   `mapstructure:"http_only"` // 默认 true
    SameSite string `mapstructure:"same_site"` // lax|strict|none，默认 lax
    MaxAge   int    `mapstructure:"max_age"`   // 秒；0=会话 cookie
}

type ServerConfig struct {
    Host              string   `mapstructure:"host"`                 // 监听地址
    Port              int      `mapstructure:"port"`
    ReadTimeout       int      `mapstructure:"read_timeout"`         // 秒
    WriteTimeout      int      `mapstructure:"write_timeout"`        // 秒
    ReadHeaderTimeout int      `mapstructure:"read_header_timeout"`  // 秒
    IdleTimeout       int      `mapstructure:"idle_timeout"`         // 秒
    ShutdownTimeout   int      `mapstructure:"shutdown_timeout"`     // 秒，优雅关闭等待
    MaxBodyBytes      int64    `mapstructure:"max_body_bytes"`       // 请求体上限
    TrustedProxies    []string `mapstructure:"trusted_proxies"`      // 反代 CIDR/IP，gin.SetTrustedProxies 用（保证 ClientIP 正确）
}

type DatabaseConfig struct {
    Default     string                       `mapstructure:"default"`     // 默认连接名，默认 "main"
    Connections map[string]DatabaseConnection `mapstructure:"connections"` // 命名连接（多数据源）
}

type DatabaseConnection struct {
    Driver          string            `mapstructure:"driver"`           // mysql|postgres|sqlite
    Host            string            `mapstructure:"host"`             // mysql/postgres；sqlite 忽略
    Port            int               `mapstructure:"port"`
    Database        string            `mapstructure:"database"`         // 库名；sqlite 时为文件路径
    Username        string            `mapstructure:"username"`
    Password        string            `mapstructure:"password"`
    Params          map[string]string `mapstructure:"params"`           // 额外 DSN 参数，覆盖框架默认值
    MaxOpenConns    int               `mapstructure:"max_open_conns"`
    MaxIdleConns    int               `mapstructure:"max_idle_conns"`
    ConnMaxLifetime int               `mapstructure:"conn_max_lifetime"` // 秒
    LogLevel        string            `mapstructure:"log_level"`         // silent|error|warn|info
}

type RedisConfig struct {
    Addr     string `mapstructure:"addr"`
    Password string `mapstructure:"password"`
    DB       int    `mapstructure:"db"`
    PoolSize int    `mapstructure:"pool_size"`
}

type JWTConfig struct {
    Default string                    `mapstructure:"default"` // 默认 guard 名（"" → "default"）
    Secret  string                    `mapstructure:"secret"`  // 兼容简写：未配置 guards 时作为 default guard 密钥
    Guards  map[string]JWTGuardConfig `mapstructure:"guards"`  // 多 guard：每个账号体系独立 secret/issuer/audience/TTL
}

type JWTGuardConfig struct {
    Secret     string `mapstructure:"secret"`      // HS 签名密钥（32+ 字节）
    Algo       string `mapstructure:"algo"`        // HS256|HS384|HS512（白名单，禁止 none）
    Issuer     string `mapstructure:"issuer"`
    Audience   string `mapstructure:"audience"`
    TTL        string `mapstructure:"ttl"`         // access token 有效期，如 "2h"
    RefreshTTL string `mapstructure:"refresh_ttl"` // refresh token 有效期，如 "720h"
}
```

**运行模式（`app.env`）**：框架只有一套运行模式概念，`app.env` 取值 `local | dev | production`（config 或 `AXON_APP_ENV`），bootstrap 据此派生 gin mode、日志 preset 与安全开关：

| env | gin mode | 日志 preset | AutoMigrate | sms/mail `log` 驱动 | 敏感脱敏 | 用途 |
|---|---|---|---|---|---|---|
| `local` | debug | console（dev） | 允许 | 允许 | 始终开启 | 本地开发 |
| `dev` | debug | console（dev） | 允许 | 允许 | 始终开启 | 联调/测试 |
| `production` | release | json→file（prod） | 禁止（仅版本化迁移） | 禁止 | 始终开启 | 生产 |

- 派生关系：`local`/`dev` → `gin.SetMode(DebugMode)`；`production` → `ReleaseMode`。日志 preset、AutoMigrate、log 驱动是否放行按此表；敏感脱敏（`logger.Mask`）在各环境始终开启。
- `app.env` 是唯一事实源，不再维护独立的 `debug/release` 开关；各能力（[logger.md](logger.md)、[database.md](database.md)、[sms.md](sms.md)、[mail.md](mail.md)）按 `app.env` 判断。

**默认值机制（覆盖合并）**：框架内置默认值用**代码级**注册——`config.defaults()` 逐叶子键 `viper.SetDefault`（struct tag 兜底）；用户 `config.toml` 只写要改的键，未写的键落到代码默认值（浅合并）；文件里的 `${VAR:-default}` / `${VAR}` 占位符按 `.env`/进程环境展开，随后 `AXON_` 环境变量再覆盖一层（`AXON_*` 值按字面生效）。生成模板对常用项使用短名占位符并把推荐变量列入 `.env.example`。业务配置段(见 [config-system.md](config-system.md))在生成项目 `config/*.go` 定义类型/默认值/校验，按 `默认值 < config.toml [section] < <section>.toml < 占位符展开 / AXON_<SECTION>_* < 运行时 Section.Set/SetTemp` 合并，未注册段/未知 key 启动报错。

加载顺序（优先级低→高）：代码默认值 → `config.toml`（`--config` 指定路径）→ `.env`/进程环境（显式 `${VAR:-default}`/`${VAR}` 占位符变量 + `AXON_*` 自动映射）→ `bootstrap.Options.Configure` → 业务配置段合并/运行时覆盖。

> 注意：部分覆盖仅对**叶子键**生效——用户只写 `[storage.disks.local] driver = "local"` 时，该盘其它字段由代码默认值兜底；默认值必须逐叶子键 `SetDefault`，否则会被零值覆盖。

**全量示例**：下方这份 `config.toml` 覆盖全部配置段与主要键（云厂商子键见对应能力文档）；脚手架模板（[scaffold.md](scaffold.md)）生成完整注释版 `config.toml`，它是运行时配置的真实来源（覆盖代码默认值），并支持业务段 `<section>.toml` 分文件合并。

**热更新**：框架内置静态配置(日志级别、JWT、cache/queue driver 等)仍要求重启生效；业务类型化配置段可通过 `Section.Set` / `SetTemp` / `Watch` 做进程内运行时覆盖与 TTL 自动回退（`config-system.md`）。Viper `WatchConfig` 未启用，不热替换整棵 `Config`。

**多实例部署前提**：session / 验证码 / 权限缓存 / 队列共享 / 定时任务锁依赖共享 `[cache] driver=redis` 或 `database`（database 需迁移 cache 表）；`memory`/`ristretto` 后端仅单实例。生产多实例部署时须共享 cache（`redis`/`database`）、`[ratelimit] driver=redis`、`[cron]` 启锁配共享 cache；`app.env=production` 下对「memory cache + 敏感共享能力」做启动期告警/拒绝。

全量 `config.toml` 示例：

```toml
[app]
name = "myapp"
env = "production"
url = "https://api.example.com"   # 对外 base URL，绝对/签名 URL 用
key = "base64:..."      # key:generate 生成，勿硬编码；生产用 ${APP_KEY} 占位符（自动映射兼容 AXON_APP_KEY）
timezone = "UTC"        # 全局时区，保存到 Application.Location()(不再修改全局 time.Local)
id_strategy = "snowflake"  # snowflake | auto（Model 基类主键策略）
snowflake_node = 1         # 雪花节点号 0..1023；多实例部署每个实例必须不同

[server]
host = "0.0.0.0"
port = 8080
read_timeout = 10
write_timeout = 10
read_header_timeout = 5
idle_timeout = 60
shutdown_timeout = 10
max_body_bytes = 8388608
trusted_proxies = ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]  # 反代 CIDR，保证 ClientIP 正确

[database]
default = "main"           # 默认连接名

[database.connections.main]
driver = "mysql"           # mysql | postgres | sqlite
host = "127.0.0.1"         # mysql/postgres；sqlite 忽略
port = 3306                # mysql/postgres；sqlite 忽略
database = "app"           # 库名；sqlite 时填文件路径（如 ./storage/app.db）
username = "root"
password = "secret"
max_open_conns = 100
max_idle_conns = 10
conn_max_lifetime = 3600
log_level = "warn"

# 可选：额外 DSN 参数，覆盖框架默认值
# mysql 默认 charset=utf8mb4&parseTime=True&loc=Local；postgres 默认 sslmode=disable
[database.connections.main.params]
# charset = "utf8mb4"

# 额外数据源（可选，多数据源）
# [database.connections.reporting]
# driver = "postgres"
# host = "127.0.0.1"
# port = 5432
# database = "reporting"
# username = "root"
# password = "secret"
# [database.connections.reporting.params]
# sslmode = "require"

[redis]
addr = "127.0.0.1:6379"
password = ""
db = 0
pool_size = 100

[cache]
driver = "redis"       # memory | redis | ristretto
default_ttl = "5m"

[http_client]
timeout = 10                 # 整体超时（秒）
connect_timeout = 3          # 连接超时（秒）
retry = 2                    # 重试次数（幂等方法才重试）
retry_wait = "200ms"
retry_max_wait = "2s"
max_idle_conns = 100
max_idle_conns_per_host = 10
skip_verify = false          # 仅测试/联调

[jwt]
default = "default"

[jwt.guards.default]
secret = "..."         # HS 密钥（32+ 字节）
algo = "HS256"         # HS256|HS384|HS512，禁止 none
issuer = "axon"
audience = "axon-app"
ttl = "2h"
refresh_ttl = "720h"

[ws]
path = "/ws"
handshake_timeout = 10
heartbeat = 30
bus_enabled = true        # Redis pub/sub 跨实例广播；单实例可关

[log]
level = "info"
format = "json"
output = "file"
gorm_level = "warn"
slow_sql = 200

[log.file]
path = "./storage/logs/app.log"
max_size = 100
max_age = 30
max_backups = 30
daily = true
local_time = true
compress = true

[storage]
default = "local"

[storage.disks.local]
driver = "local"
path = "/storage"       # URL 前缀，文件存框架固定目录 ./storage/objects（URL 由 local 驱动生成，静态路由由业务自挂或反向代理提供）

[storage.disks.s3]
driver = "s3"
endpoint = "s3.amazonaws.com"   # 自建 MinIO 改 "127.0.0.1:9000"
region = "us-east-1"
bucket = "my-bucket"
access_key = "AKIA..."
secret_key = "..."
use_ssl = true                  # AWS/公网 HTTPS；本地 MinIO 可设 false
# S3 不支持逐对象 ACL；访问控制请用 bucket policy（acl 留空）
domain = ""                     # 可选：自定义绑定域名/CDN

[storage.disks.oss]
driver = "oss"
endpoint = "oss-cn-hangzhou.aliyuncs.com"
bucket = "my-bucket"
access_key = "LTAI..."
secret_key = "..."
domain = ""                     # 可选：自定义绑定域名/CDN

[storage.disks.cos]
driver = "cos"
region = "ap-guangzhou"
bucket = "my-bucket-1250000000"
secret_id = "AKID..."
secret_key = "..."
domain = ""                     # 可选：自定义绑定域名/CDN

[storage.disks.obs]
driver = "obs"
endpoint = "obs.cn-north-4.myhuaweicloud.com"
bucket = "my-bucket"
access_key = "..."
secret_key = "..."
domain = ""                     # 可选：自定义绑定域名/CDN

[storage.disks.kodo]
driver = "kodo"
bucket = "my-bucket"
access_key = "..."
secret_key = "..."
domain = "cdn.example.com"

[queue]
driver = "redis"
concurrency = 10
retry_max = 3

[queue.redis]
stream = "events"
group = "app-consumer"

[queue.database]
table = "queue_jobs"
poll_interval = "100ms"

[queue.rocketmq]
endpoint = "127.0.0.1:9876"
access_key = "..."
secret_key = "..."
producer_group = "app-producer"
consumer_group = "app-consumer"

[queue.rabbitmq]
url = "amqp://guest:guest@127.0.0.1:5672/"
exchange = "app.exchange"

[queue.nsq]
nsqd = ["127.0.0.1:4150"]
lookupd = ["127.0.0.1:4161"]

[i18n]
default = "zh"
languages = ["zh", "en"]
dir = "./locales"

[cron]
enabled = true
timezone = "Asia/Shanghai"
lock_ttl = 60            # leader 租约 TTL（秒），>0 启用；跨实例需共享 redis/database cache

[captcha]
mode = "image"           # image | behavior

# image 参数
type = "digit"
length = 4
width = 120
height = 40

# behavior 参数（mode = "behavior" 时生效）
behavior_type = "slide"  # slide | drag | click | rotate
tolerance = 5

# 通用
ttl = 120

[sms]
driver = "log"           # 本地开发默认 log，生产切 aliyun/tencent/huawei
default_sign = "【某某】"

[sms.aliyun]
access_key_id = "LTAI..."
access_secret = "..."
endpoint = "dysmsapi.aliyuncs.com"
sign_name = "某某"

[sms.tencent]
secret_id = "AKID..."
secret_key = "..."
region = "ap-guangzhou"
sdk_app_id = "1400xxxxx"
sign_name = "某某"

[sms.huawei]
access_key = "..."
secret_key = "..."
region = "cn-north-4"
endpoint = "sms.cn-north-4.myhuaweicloud.com"
sign_id = "..."
sender = "..."

[view]
dir = "./views"           # 模板目录

[vite]
enabled = false           # 纯 API 项目关；SSR + 前端构建开
public_dir = "./public"
build_dir = "build"
hot_file = "hot"

[tracing]
enabled = false
endpoint = "localhost:4317"
service_name = ""
sample_ratio = 0.1

[mail]
driver = "log"            # 本地默认 log，生产切 smtp/aliyun/tencent/sendcloud
from = "noreply@example.com"

[mail.smtp]
host = "smtp.example.com"
port = 465
username = "noreply@example.com"
password = "..."
ssl = true

[mail.aliyun]
access_key_id = "LTAI..."
access_secret = "..."
endpoint = "dm.aliyuncs.com"
account_name = "noreply@example.com"

[mail.tencent]
secret_id = "AKID..."
secret_key = "..."
region = "ap-hongkong"
from_email = "noreply@example.com"

[mail.sendcloud]
api_user = "..."
api_key = "..."
from = "noreply@example.com"

[session]
cookie_name = "axon_session"
ttl = 7200
http_only = true
secure = false        # 生产 HTTPS 设 true
same_site = "lax"
domain = ""
path = "/"

[cookie]              # 业务 cookie 默认属性（session cookie 仍用上面的 [session]）
path = "/"
domain = ""
secure = false        # 生产 HTTPS 设 true
http_only = true
same_site = "lax"     # lax | strict | none；none 必须配 secure=true
max_age = 0           # 秒；0=会话 cookie

[csrf]
enabled = true
header_name = "X-CSRF-Token"
field_name = "_csrf"
safe_methods = ["GET", "HEAD", "OPTIONS", "TRACE"]

[cors]
allowed_origins = ["http://localhost:3000"]
allowed_methods = ["GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"]
allowed_headers = ["Authorization", "Content-Type"]
exposed_headers = []
allow_credentials = false
max_age = 3600

[ratelimit]
enabled = true
driver = "redis"       # memory | redis
requests = 100
window = "1m"
key_by = "ip"          # ip | user | ip+user
trust_proxy = true

[api_docs]
enabled = false
path = "/docs"
spec_path = "/openapi.json"
ui = "scalar"          # scalar | none
scalar_js_url = "https://cdn.jsdelivr.net/npm/@scalar/api-reference@1.88.2/dist/browser/standalone.js"
title = ""             # 空 = "<app.name> API"
description = ""
```

## 7. 决策索引

| 编号 | 主题 | 结论 | 详述 |
|---|---|---|---|
| Q-1 | 模块定位 | 脚手架生成器（框架库 + `axon new` 模板生成） | [scaffold.md](scaffold.md) |
| Q-2 | 权限来源 | 可插拔 Authorizer：JWT 只放身份，权限码请求时查缓存/DB | [auth.md](auth.md) |
| Q-3 | DI 风格 | 扁平装配：Application 具体字段 + Options 注入 + 顺序构造 | [core-architecture.md](core-architecture.md) |
| Q-4 | WebSocket 库 | gorilla/websocket | [websocket.md](websocket.md) |
| Q-5 | CLI 范围 | 全上：new / serve / migrate / routes:list / key:generate | [core-architecture.md](core-architecture.md) |
| Q-6 | 配置格式 | TOML（服务器 vim 编辑 YAML 易缩进/格式出错；viper 原生支持 toml） | 本节 §6 |
| Q-7 | 文件存储 | local + S3 + OSS / COS / OBS / Kodo，`Storage` 接口 + 多盘 | [storage.md](storage.md) |
| Q-8 | 日志 | 统一 `logger` 包：业务/gorm/gin 三处同出口，按日 + 按大小轮转 | [logger.md](logger.md) |
| Q-9 | 消息队列 | 自建 `Queue` 接口 + 6 驱动（redis/database/sync/rocketmq/rabbitmq/nsq），统一重试与死信 | [queue.md](queue.md) |
| Q-10 | 事件系统 | 自研进程内 `Dispatcher`（worker pool + panic 恢复 + 队列桥接） | [event.md](event.md) |
| Q-11 | 加解密 | `app.key` + AES-256-GCM + bcrypt 密码哈希(独立于 app.key) + gorm `Encrypted` | [crypt.md](crypt.md) |
| Q-12 | 本地化 | go-i18n/v2 + TOML 消息文件，错误码映射本地化 | [i18n.md](i18n.md) |
| Q-13 | 定时任务 | robfig/cron/v3 + Redis 分布式锁防重复执行 | [cron.md](cron.md) |
| Q-14 | 通用工具 | 自研 `util` 包（仅标准库），移除 lancet 依赖 | 本节 §5、[utils.md](utils.md) |
| Q-15 | 验证码 | 双模式 image + behavior，存储复用框架 cache | [captcha.md](captcha.md) |
| Q-16 | 短信 | `Sender` 接口 + 驱动接口注入（阿里/腾讯/华为/log） | [sms.md](sms.md) |
| Q-17 | 邮件 | `Mailer` 接口 + 驱动接口注入（SMTP/阿里/腾讯/SendCloud/log） | [mail.md](mail.md) |
| Q-18 | 表单验证 | validator/v10 + i18n 错误消息 + `Context.BindAndValidate` | [validate.md](validate.md) |
| Q-19 | 会话 | 自研服务端 Session（cookie 只放 ID，数据存框架 cache） | [session.md](session.md) |
| Q-20 | CSRF | 自研同步令牌，token 存 session，恒定时间比较 | [session.md](session.md) |
| Q-21 | make 命令 | 文件生成 18 类（model/repository/handler/test/service/request/provider/command/middleware/event/listener/job/notification/policy/task/migration/factory/seeder），复用 new 模板引擎 | [scaffold.md](scaffold.md) |
| Q-22 | 工厂/填充 | faker 用 gofakeit/v7 直接引用；框架提供 Factory + Seeder + `go run . seed` | [factory.md](factory.md) |
| Q-23 | 包分层 | 单向 DAG：support → 叶子 → router → middleware → bootstrap；Context 方法集中在 router 增量添加 | [core-architecture.md](core-architecture.md) |
| Q-24 | gorm 二次封装 | 约定优先（减少 tag）+ Model 基类（雪花 ID/软删）+ 泛型 Repository + DB() 逃逸口；不重写 tag/DSL | [database.md](database.md) |
| Q-25 | 多数据源 | `default` + `connections.*` 命名连接 + `database.Manager`；读写分离用 gorm `dbresolver` 后置 | [database.md](database.md) |
| Q-26 | HTTP 客户端 | resty 底座 + 框架薄封装（默认超时/重试/日志/request-id/JSON）；不重写客户端 | [httpclient.md](httpclient.md) |
| Q-27 | 测试 | Go testing+httptest;框架提供 testutil（HTTP harness + DB helper + WithAuth 注入）;mock 优先接口 fake,不强制第三方 mock 库 | [testing.md](testing.md) |
| Q-28 | 视图渲染 | html/template + 框架薄层（集中加载/布局约定/模板函数/c.Render）；不做 Blade 式继承引擎 | [view.md](view.md) |
| Q-29 | 路由增强 | 借鉴 Laravel Go：Resource 路由（7 CRUD）+ Fallback + MethodOverride + FromRoute 绑模型 | [core-architecture.md](core-architecture.md) |
| Q-30 | Vite 资产管线 | 可选组件（默认关）：dev 走 hot-file 检测 HMR、prod 读 manifest hash | [vite.md](vite.md) |
| Q-31 | 授权策略 | Policy 资源级授权（叠加 RBAC）：`Can(action, resource)` 先 Policy 后权限码 | [auth.md](auth.md) |
| Q-32 | 分布式锁 | 抽 cron 的 SET NX + Lua 续期/owner 校验为通用 `lock.Lock`，后端跟随框架 cache | [lock.md](lock.md) |
| Q-33 | 通知 | 多通道编排层，复用 mail/sms/ws，单通道失败隔离 | [notification.md](notification.md) |
| Q-34 | 追踪 | OpenTelemetry OTLP，埋 gin/gorm/httpclient/queue，与 request-id 打通 | [tracing.md](tracing.md) |
| Q-35 | 业务 Cookie | 独立 `cookie` 包 + `[cookie]` 默认配置，raw/签名/AES-GCM 加密；session cookie 保持独立 | [cookie.md](cookie.md) |
| Q-36 | 业务命令 | 模板带 `app/console/hello.go` starter + `axon make command`；业务命令注册后自动 `defer shutdownBooted()`，返回/报错路径均清理单例资源 | [scaffold.md](scaffold.md) |
| Q-37 | 模板可用性 | 生成完整注释 `config.toml` 与项目 `README.md` 能力速查；starter 增加 web session/cookie/CSRF 表单与 request DTO；`axon make middleware` 生成 `app/middleware/<name>.go` | [scaffold.md](scaffold.md) |
| Q-38 | 业务构件 make | 新增 event/listener/job/notification/request/policy/task 生成器；注册表 + `init` 自动接线与显式切片约定并存 | [scaffold.md](scaffold.md) |
| Q-39 | 异步 worker | 生成 `worker` 命令并发消费 event bridge / notifications / job topics，支持信号优雅退出 | [scaffold.md](scaffold.md) |
| Q-40 | 能力手册与示例 | 新增按能力拆分的配置/用法/示例手册(`docs/manual/<capability>.md`);生成项目提供可编译的 `examples/` 示例包与 notification starter | [manual/README.md](../manual/README.md) |
| Q-41 | 模板缺口补齐 | 生成项目增加 auth(`/api/me` + `token:issue`)、数据库 starter 链路(Post/仓储/迁移/工厂/填充/provider)、受保护 `/ws` 与 database/mail_sms/i18n 示例;`make` 扩充 repository/test 至 18 类 | [scaffold.md](scaffold.md) |
| Q-42 | API 文档 | OpenAPI 3.0.3 自研生成器(路由元数据 + DTO 反射,无注释重复)+ Scalar UI(可替换/可自托管);CLI `docs:generate` 与可选 `/openapi.json`、`/docs` | [api-docs.md](api-docs.md) |
| Q-43 | 配置系统 | 框架内置段保持强类型字段;业务段用 `config.Section[T]` 在项目 `config/*.go` 定义并由 `init` 注册;按 Go 默认 `< config.toml [section] < <section>.toml < AXON_* 环境变量 < 运行时 Set/SetTemp` 合并;运行时读取走 atomic snapshot + TTL + typed watcher;不启用 Viper 整树 watch 热替换 | [config-system.md](config-system.md)、[manual/configuration.md](../manual/configuration.md) |

## 8. 目录结构

```
axon/
├── app.go                    # Application 组合根
├── scaffold/                 # 脚手架模板（embed.FS 内嵌）
│   └── templates/            # app/internal/database/… 项目骨架 + make/ 单文件模板
├── bootstrap/
│   ├── bootstrap.go          # Run() 生命周期
│   ├── run.go                # 根命令树与惰性 boot / teardown
│   ├── serve.go              # serve 命令
│   ├── migrate.go            # migrate/rollback/status/fresh
│   ├── routes.go             # routes:list
│   ├── seed.go               # seed
│   └── keygen.go             # key:generate
├── router/
│   ├── router.go             # Router + buildChain + Routes() + 鉴权钩子
│   ├── route.go              # Route / HandlerFunc / MiddlewareFunc / AuthMode
│   ├── context.go            # Context 核心（KV + 输入 getter + Identity）
│   ├── context_response.go   # c.Success/Fail/FailWithData/Paginate/SuccessCursor/CursorPaginate（T6）
│   ├── context_i18n.go       # c.T/Lang（T17）
│   ├── context_validate.go   # c.BindAndValidate（T24）
│   ├── context_session.go    # c.Session（T25）
│   ├── context_view.go       # c.Render（T33）
│   ├── context_auth.go       # c.Can（T36）
│   ├── group.go              # 分组
│   └── url.go                # URL 生成（具名路由 + 签名 URL）
├── middleware/
│   ├── auth.go               # AuthRequired/Require（构造函数注入）
│   ├── recovery.go           # panic 恢复
│   ├── accesslog.go          # 访问日志
│   ├── request_id.go         # request-id 注入
│   ├── lang.go               # i18n 语言解析
│   ├── session.go            # 会话中间件
│   ├── csrf.go               # CSRF 中间件
│   ├── method_override.go    # _method 表单方法伪装
│   ├── body_limit.go         # max_body_bytes（413）
│   ├── cors.go
│   └── ratelimit.go
├── http/
│   ├── response.go           # 统一信封 + Success/Fail
│   └── errors.go             # 业务错误码
├── httpclient/
│   └── client.go             # resty 封装（默认超时/重试/request-id）
├── validate/
│   └── validate.go           # Validator + Translate + 自定义规则 + BindAndValidate
├── view/
│   └── render.go             # Renderer（加载目录 + 模板函数 t/url/csrf/asset）
├── vite/
│   └── vite.go               # hot-file 检测 + manifest 解析（可选）
├── session/
│   ├── session.go            # Session + Get/Set/Delete/Save/Destroy
│   └── manager.go            # Manager + 中间件 + cookie 处理
├── cookie/
│   └── cookie.go             # Manager：业务 cookie 默认属性/签名/加密
├── csrf/
│   └── csrf.go               # CSRF 中间件 + Token
├── config/
│   ├── config.go             # 内置 Config 结构 + 加载
│   ├── section.go            # 泛型 Section[T](默认/校验/解码/Set/SetTemp/Watch)
│   ├── section_loader.go     # config.toml [section] + <section>.toml + 环境变量合并
│   └── section_store.go      # atomic snapshot + TTL + 类型化 watcher
├── tracing/
│   └── tracing.go            # OTel Init + 埋点（gin/gorm/httpclient/queue）
├── logger/
│   ├── logger.go             # 统一入口：Init/L/Info/Warn/With/WithContext/Sync
│   ├── config.go             # LogConfig + LogFileConfig
│   ├── rotate.go             # 旋转 writer（按大小 + 按日）
│   ├── gorm.go               # gorm logger 适配器
│   ├── gin.go                # gin 访问日志中间件 + writer 桥
│   └── context.go            # request-id 注入与提取
├── database/
│   ├── manager.go            # 多数据源 Manager
│   ├── gorm.go               # gorm Provider
│   ├── migrate.go            # 迁移骨架
│   ├── model.go              # Model 基类（雪花 ID/软删）
│   ├── repository.go         # 泛型 Repository
│   └── bind.go               # FromRoute 绑模型
├── redis/
│   └── redis.go              # redis Provider
├── factory/
│   └── factory.go            # Define/Make/Create/Count/State
├── seed/
│   └── seeder.go             # Seeder 接口 + Register
├── cache/
│   └── cache.go              # CacheInterface + 驱动注册（memory/redis/ristretto/database）
├── captcha/
│   ├── captcha.go            # Captcha 接口 + Payload
│   ├── image.go              # base64Captcha 图片模式
│   └── behavior.go           # go-captcha 行为式（滑动/点选/旋转）
├── sms/
│   ├── sms.go                # Sender 接口 + SendRequest/SendResult + 驱动接口注入
│   ├── aliyun.go             # 阿里云短信
│   ├── tencent.go            # 腾讯云短信
│   ├── huawei.go             # 华为云短信
│   └── log.go                # log 开发驱动（不真发）
├── notification/
│   └── notification.go       # Notifier + 多通道分发
├── mail/
│   ├── mail.go               # Mailer 接口 + Message/Attachment + 驱动接口注入
│   ├── smtp.go               # SMTP 驱动（go-mail）
│   ├── aliyun.go             # 阿里云 DirectMail
│   ├── tencent.go            # 腾讯云 SES
│   ├── sendcloud.go          # SendCloud
│   └── log.go                # log 开发驱动（不真发）
├── filesystem/
│   ├── storage.go            # Storage 接口 + FileInfo + PutOption
│   ├── filesystem.go         # 多盘管理器 Filesystem
│   ├── local.go              # 本地驱动
│   ├── s3.go                 # S3/MinIO 驱动
│   ├── oss.go                # 阿里云 OSS
│   ├── cos.go                # 腾讯云 COS
│   ├── obs.go                # 华为云 OBS
│   └── kodo.go               # 七牛云 Kodo
├── queue/
│   ├── queue.go              # Queue 接口 + Message + Handler + 选项
│   ├── retry.go              # 统一重试 + 死信封装
│   ├── redis.go              # Redis Streams 驱动
│   ├── database.go           # database 队列驱动
│   ├── memory.go             # memory 开发/测试驱动
│   ├── sync.go               # sync 开发/测试驱动
│   ├── rocketmq.go           # RocketMQ 驱动
│   ├── rabbitmq.go           # RabbitMQ 驱动
│   └── nsq.go                # NSQ 驱动
├── event/
│   ├── event.go              # Event + Handler
│   ├── dispatcher.go         # Dispatcher + worker pool
│   └── queue_bridge.go       # EmitQueue 桥接
├── crypt/
│   ├── cipher.go             # AES-256-GCM / HMAC / Hash / Random
│   └── encrypted.go          # gorm Encrypted 类型
├── lock/
│   └── lock.go               # 通用分布式锁（SET NX + Lua）
├── i18n/
│   └── i18n.go               # Manager（go-i18n/v2 封装）
├── cron/
│   └── scheduler.go          # Scheduler（cron/v3 + 分布式锁）
├── auth/
│   ├── jwt.go                # JWTManager
│   ├── authorizer.go         # Authorizer 接口 + RBAC 实现
│   └── policy.go             # Policy 资源级授权 + Can
├── websocket/
│   ├── manager.go            # hub
│   └── connection.go         # 连接 + 读写泵
├── cmd/
│   ├── main.go               # CLI 入口（bootstrap.NewRootCommand + new/make）
│   ├── new.go                # 脚手架生成（axon new）
│   └── make.go               # 文件生成（axon make）
├── testutil/                 # 测试辅助（HTTP harness + DB helper；仅测试用，非运行时 Provider）
│   ├── app.go
│   ├── request.go
│   ├── response.go
│   └── db.go
├── apidoc/                   # OpenAPI 3.0 生成器 + Scalar HTML 渲染
├── util/                     # 通用工具（仅标准库）：字符串/切片/日期/数字/类型转换
│   ├── convert.go
│   ├── string.go
│   ├── slice.go
│   ├── datetime.go
│   └── number.go
└── support/                  # 共享值类型（Identity + context key 常量），零依赖
    ├── identity.go
    └── keys.go
```
