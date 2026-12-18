# 组合根、启动与配置

> 状态:已确认|日期:2026-12-17
> 关联代码:`app.go`、`bootstrap/`、`config/`、`main.go`
> 契约:[core-architecture.md](../architecture/core-architecture.md)、[framework-overview.md](../architecture/framework-overview.md) §6
> 取代:无|被取代:无
>
> 全局安装/快速开始见 [getting-started.md](getting-started.md)；全量配置说明见 [configuration.md](configuration.md)；目录与扩展位置见 [project-structure.md](project-structure.md)。

## 1. 配置

```toml
[app]
name = "demo"
env = "local"                    # local | dev | production
url = "https://example.com"      # 对外 base URL(签名 URL/绝对 URL)
key = "${APP_KEY}"               # 必需,base64 32 字节;来自 .env(旧模板兼容 AXON_APP_KEY)
timezone = "UTC"                 # 全局时区
id_strategy = "snowflake"        # snowflake | auto
snowflake_node = 1               # 0..1023,多实例必须不同

[server]
host = "0.0.0.0"
port = 8080
read_timeout = 10                # 秒
write_timeout = 10
read_header_timeout = 5
idle_timeout = 60
shutdown_timeout = 10
max_body_bytes = 8388608
trusted_proxies = ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]
```

- 配置加载顺序:默认值 → `config.toml`(含`${VAR:-default}`/`${VAR}`占位符) → `.env`/环境变量(占位符变量 + `AXON_*` 自动映射);`.env` 会在单次 `config.Load` 期间临时应用于进程环境(已有环境变量优先)并在 Load 返回/报错前精确恢复,不会泄漏到后续 Application 或子进程。并发配置加载已串行化避免临时环境串扰。
- 字符串配置支持 `${VAR:-default}` 与 `${VAR}` 占位符展开:`${VAR:-default}` 在变量未设置/为空时用默认值,`${VAR}` 无默认值;普通 `$`/`$VAR` 原样保留。生成模板使用短名(如 `APP_KEY`/`JWT_SECRET`/`DB_HOST`),`.env.example` 列出推荐变量;未用占位符的键仍可用 `AXON_*` 覆盖。
- `app.env=production` 时:bootstrap 自动将日志 preset 设为 `json/file`(除非显式设置 `log.format`/`log.output`),禁用 `database.AutoMigrate`,拒绝 `sms/mail driver=log`;启动校验强制 `session.secure=true`、`cookie.secure=true`、拒绝 `api_docs.enabled=true`(local/dev only),并检查 `app.key`、CORS `*`+credentials、`server.trusted_proxies` 不允许 `*`/`0.0.0.0/0`/`::/0` 等全网范围、session `SameSite=None`+Secure 等。

## 2. 启动入口

生成项目 `main.go`:

```go
opts := bootstrap.Options{
    Name:      "demo",
    Version:   "0.1.0",
    Providers: app.Providers,
    Commands:  app.Commands,
    Configure: app.Configure,
}
if err := bootstrap.Run(opts); err != nil { ... }
```

`bootstrap.Run(Options)` 构建 cobra 根命令并执行;`--config` 可在启动时覆盖默认配置路径(默认 `./config.toml`)。可用命令:`serve`、`migrate`/`migrate:rollback`/`migrate:status`/`migrate:fresh`、`routes:list`、`docs:generate`、`key:generate`、`seed`;生成项目另有 `hello`、`worker`、`token:issue`。

- `migrate` 系列、`seed`、`routes:list` 使用最小 boot profile:加载配置/日志/数据库/router 与轻量内存 provider 脚手架(事件注册/Cron 注册但不启动、不连接 Redis/WebSocket/notification/queue),Redis 不可达时仍可执行。若提供 `app.key`(含 previous key)或 `bootstrap.Options.Cipher`,最小 profile 也会装配 cipher,使 `crypt.Encrypted` 字段和 `seed` 正常加解密;两者都缺失时维护命令仍可运行,但 `app.Cipher()` 为 nil、加密字段写入会报 `no cipher configured`。
- `serve`、`docs:generate`、业务命令使用完整 `Bootstrap`,要求 Redis 等完整依赖可用。

### Options 常用字段

| 字段 | 用途 |
|---|---|
| `Name`/`Version`/`ConfigPath` | 应用元信息与默认配置路径 |
| `Providers []axon.Provider` | 业务装配函数,在内置单例构造后依次运行;用于挂路由/注册事件任务/覆盖默认能力 |
| `Commands []axon.CommandProvider` | 业务 cobra 命令;命令内 `boot()` 惰性启动应用 |
| `Configure func(*config.Config) error` | 代码级配置(TOML 无法表达的动态 disks/connections、程序化密钥等) |
| `Authorizer auth.Authorizer` | 构造期覆盖默认 RBACAuthorizer |
| `Cache cache.CacheInterface` / `CacheDrivers` | 构造期覆盖/扩展缓存后端 |
| `Database *database.Manager` | 构造期注入数据库 Manager;bootstrap 会绑定 Application scope 并执行 Validate |
| `Redis *goredis.Client` | 构造期注入 Redis 客户端(仍执行 Ping 校验) |
| `Cipher *crypt.Cipher` | 构造期注入 cipher(可省略 app.key);优先于 `app.key`,且对 full/minimal profile 均生效 |
| `Logger *zap.Logger` | 构造期注入 Application logger(全局 logger 兼容桥仍初始化) |
| `JWT *auth.GuardRegistry` | 构造期注入 JWT guard registry |
| `FilesystemDrivers`/`QueueDrivers`/`MailDrivers`/`SmsDrivers` | 注入自定义驱动 |
| `EventDispatcher *event.Dispatcher` | 覆盖事件调度器 |
| `Cookie`/`Filesystem`/`HTTPClient`/`Queue`/`Mailer`/`SMS`/`I18n`/`Captcha`/`Session`/`Cron`/`Validator`/`View`/`WebSocket`/`Notifier` | 构造期注入对应非核心能力实例;bootstrap 跳过该能力默认构造并直接绑定到 Application |

**T93 Provider setter 迁移表**:以下旧 Provider 内 setter 已弃用并在 Provider 阶段返回迁移错误;请改为在 `bootstrap.Options` 中注入:
| 旧 Provider setter | 构造期 Options 字段 |
|---|---|
| `app.SetCookie` | `Options.Cookie` |
| `app.SetFilesystem` | `Options.Filesystem` |
| `app.SetHTTPClient` | `Options.HTTPClient` |
| `app.SetQueue` | `Options.Queue` |
| `app.SetMailer` | `Options.Mailer` |
| `app.SetSMS` | `Options.SMS` |
| `app.SetI18n` | `Options.I18n` |
| `app.SetCaptcha` | `Options.Captcha` |
| `app.SetSession` | `Options.Session` |
| `app.SetCron` | `Options.Cron` |
| `app.SetValidator` | `Options.Validator` |
| `app.SetView` | `Options.View` |
| `app.SetWebSocket` | `Options.WebSocket` |
| `app.SetNotifier` | `Options.Notifier` |
| `app.SetEventDispatcher` | `Options.EventDispatcher` |
| `app.SetDatabase/SetRedis/SetCache/SetJWT/SetAuthorizer/SetCipher/SetLogger` | `Options.Database/Redis/Cache/JWT/Authorizer/Cipher/Logger` |

## 3. 生命周期(固定顺序)

1. 加载配置(临时应用 `.env` → TOML → env，返回时恢复 `.env` 环境)→ `ApplyProductionLogPreset` → `Options.Configure` → 重新应用 preset → `validateConfig`（纯配置校验，不改动全局运行环境）。
2. 快照旧全局运行环境并认领全局 epoch，初始化本 Application 的独立 logger sink（安装兼容全局 logger 但不关闭其它 Application sink）、gin 日志桥并设置时区、ID 策略与雪花 node、database env；失败时仅在仍拥有该 epoch 且目标未关闭时恢复旧值。启动过程由进程级启动锁串行化，重叠 Bootstrap 等待前一次结束后再开始。Gin mode 在 `serve` 开始时设置；两个同时 serving 的 Application 若 env 对应 mode 不同会以 `gin mode is process-global` 明确拒绝，避免互相覆盖。
3. 初始化 tracing(可选;`enabled=false` 不会关闭既有 provider；失败/回滚按快照 generation 与 provider 所有权恢复,不覆盖更新的 provider);创建 router 并装配固定中间件(AccessLog→Recovery→RequestID→[Tracing]→CORS→BodyLimit→Lang)。
4. assemble 按依赖顺序构造内置单例:cipher → cookie → database → redis → cache → jwt/authorizer → filesystem → httpclient → queue → event dispatcher → i18n → validator → captcha → sms → mail → 限流(ip 维度) → session → view(可选) → cron → websocket → notifier;每建一个资源即注册 close hook,失败时逆序清理。
5. 运行业务 `Providers`;tracing 对 provider 覆盖/构造的 gorm/queue/httpclient 补埋点;内置 dispatcher/notifier/session 中间件重绑到 Provider 覆盖后的最终实例;`app.SetCache` 传播到 JWT/默认 RBAC/captcha/session/cron,并仅在 Provider 未显式调用 `Notifier.SetDedupStore` 时注入默认通知 dedup cache(显式配置含关闭不会被覆盖)。
6. `finalizeRouter`:auth/permission factories、user/ip+user 限流(post-auth,并与 `.Auth()` 失败路径共享同一 limiter 的 IP 回退桶)、websocket hub、i18n/validator、per-request service injector、health 路由;随后 `app.Seal()` 冻结运行期依赖 setter。
7. `serve`:启动时再次 `app.Seal()` 防卫手工组建的 Application,然后启动 HTTP、静态文件 wrapper、cron;SIGINT/SIGTERM 时优雅关闭:停止接收新请求并关闭 WebSocket → `Shutdown` 等待在途请求(超时取消请求 context/强制关闭连接,再 bounded grace 等待 handler 与 WS 泵退出,确保 session Save 完成) → 逆序执行 close hooks → `logger.Sync()`。

启动中途失败会自动执行所属 `Application` 的 close hooks + logger.Sync(包含已打开的 DB/Redis 连接池),并在仍拥有全局 epoch 时恢复启动前快照的 `time.Local`、Gin mode、database 全局状态、tracing 与 logger;失败回滚不会覆盖更新的 Application,也不会把已关闭的 logger sink/provider 重新恢复为活动状态(logger 快照会延迟旧 sink 的文件关闭直到恢复/释放归属)。`app.OnClose(fn)` / `app.RegisterProbe(name, fn)` 可在 Provider 中追加自定义清理与就绪探针(探针通过 `GET /readyz` 暴露;内置 database/redis/queue 探针各限时 2s,自定义探针自行控制超时)。兼容包级 `bootstrap.OnClose` / `RegisterProbe` 会委托未关闭的当前活跃/最近启动的 `Application`(无活跃应用或 active app 已关闭时进入 bootless fallback lifecycle);多个 Application 同进程时应使用 `app.OnClose/RegisterProbe/Close/RunProbes` 以隔离 hooks/probes。nil hook/probe 会被忽略,单个 hook/probe panic 会被 recover 并记录 stack,不阻断其余清理或就绪检查。Provider 中 `app.SetCache` 会传播到内置 JWT/默认 RBAC/captcha/session/cron 锁/通知去重组件;`app.SetDatabase`/`app.SetRedis` 不会重建已构造的 cache/queue/限流器/WS bus,需要整体切换 Redis/DB 请在 Provider 中重建对应组件或通过配置/Options 注入。

- **多 Application 并发(T92)**:每个 Application 拥有独立 logger sink 与 tracing provider;请求、AccessLog、Recovery、gorm/queue/httpclient 埋点按应用归属路由,交替关闭不会错误关闭其他应用的 sink/provider。包级 `logger.Info`/`logger.L()`/`tracing.Tracer()` 仍指向最近安装的存活实例作为兼容回退。Gin mode 为进程级:仅在 `serve` 启动时按 `app.env` 设置(debug/release),两个同时 serving 的应用 mode 不同会被明确拒绝(`gin mode is process-global`);同 env 类别(local/dev)可共存。

## 4. 在业务代码里使用配置

```go
cfg := app.Config()
if cfg != nil {
    base := cfg.App.URL
    _ = base
}
// 独立读取环境变量(不依赖 app)
secret := config.Env("THIRD_PARTY_KEY", "")
```

`Options.Configure` 示例(动态磁盘/连接):

```go
Configure: func(cfg *config.Config) error {
    cfg.Storage.Disks["documents"] = config.StorageDisk{Driver: "local", Path: "/documents"}
    return nil
}
```

## 5. 生成项目对应文件

- `main.go`:bootstrap.Options 与运行入口
- `app/configure.go`:代码级配置示例
- `app/providers.go`:Providers/Commands 列表及事件/任务接线
- `config.toml`:完整注释配置;`.env`/`.env.example`:密钥

## 6. Application 作用域与构造期注入(T80)
- `Application` 提供 `Location()/IDStrategy()/SnowflakeNode()/PolicyRegistry()/Factories()/Seeders()/CryptScope()` 等实例作用域入口;`app.DB()` 的 Manager/GORM 连接绑定 DB scope,按该 Application 的时区/ID 策略/雪花 node 生成 `database.Model` ID 和时间。
- 命名空间化 registry:`auth.NewScopedPolicyRegistry`/`factory.NewScopedRegistry`/`seed.NewScopedRegistry` 返回带默认全局回退的 scoped registry;`app.RegisterPolicy`、`factory.DefineIn(app.Factories(),...)`、`app.Seeders().Register(...)` 互相隔离;兼容入口 `auth.RegisterPolicy`/`factory.Define`/`seed.Register`/`crypt.Default`/`database.Set*` 仍作用于进程级默认值,供 init 与旧代码使用。
- 核心依赖 setter(`SetConfig/SetEnv/SetLogger/SetRouter/SetDatabase/SetRedis/SetCache/SetJWT/SetAuthorizer/SetCipher/SetLocation/SetIDStrategy/SetSnowflakeNode`)在框架装配完成后拒绝 Provider 阶段替换(错误包含 `core dependency` 与 `bootstrap.Options` 指导);构造期通过 `Options.Database/Redis/Cipher/Logger/JWT/Cache/Authorizer` 注入。T93 起 Mailer/SMS/Queue/EventDispatcher/Filesystem/HTTPClient/Captcha/Cookie/Cron/Session/View/WebSocket/Validator/Notifier 等非核心 setter 同样在 Provider 阶段被拒绝(错误包含组件名、`bootstrap.Options` 与 Provider setter deprecated 提示),新代码统一通过 `bootstrap.Options` 构造期注入;仅手动 `axon.NewApplication` 在 `SealCore` 前的兼容构造路径仍可调用这些 setter。`Seal()` 后所有 setter 拒绝。
- `time.Local` 不再由 bootstrap 修改;需要按 Application 取时区请使用 `app.Location()` 或 DB scope(MySQL DSN Loc/NowFunc)。`crypt.Default`/package logger/tracing/database env 等仍保留兼容全局入口,但失败回滚与生命周期按 T73 所有权校验。
## 7. 注意

- 内置配置(`config.toml`/`AXON_*` 的 `Config` 字段)修改需重启生效;业务类型化 `config.Section[T]` 支持运行时 `Set/SetTemp/Watch` 热覆盖(见 [configuration.md](configuration.md))。
- 多实例部署需共享 cache(redis/database)并为每个实例配置不同 `snowflake_node`;同进程切换雪花 node(A→B→A)会按节点保留各自最后 ID 高水位,不会因重切回旧节点重复生成 ID。
- **进程运行时契约**:一个进程只支持一个活跃运行时 `Application`。多个 Application 仅适用于顺序启动、生命周期/测试隔离且不依赖冲突内核配置的场景(需各自使用 `app.Close/OnClose/RegisterProbe/RunProbes`);禁止并发/重叠异构启动或依赖 `policy/factory/seeder/crypt` 默认全局注册表相互隔离——这些默认全局仍为进程级,完整 per-Application 注入留后续版本(当前版本已串行化 Bootstrap 并对全局 epoch/关闭目标做所有权校验)。关闭当前 active Application 后,包级 `bootstrap.OnClose/RegisterProbe/RunProbes/RunCloseHooks` 不再命中已关闭应用而回到 fallback lifecycle。
- close hooks/probes 归属于各自 `Application`;多个 Application 同进程时使用 `app.OnClose/RegisterProbe/Close/RunProbes`;包级 `bootstrap.OnClose/RegisterProbe` 兼容入口委托当前活跃/最近启动的 Application(无活跃应用时落到 fallback lifecycle)。
- **依赖 setter 阶段契约**:Provider 阶段不能调用 `SetXxx` 覆盖任何已装配能力(Mailer/SMS/Queue/... 会返回迁移错误并记录日志,原运行依赖保持不变);需要在构造期替换时使用 `bootstrap.Options` 的对应字段。手动 `axon.NewApplication` 在 `SealCore` 前的旧构造路径仍允许非核心 setter。Bootstrap finalize 后/服务启动后 `app.Seal()` 冻结所有依赖 setter。`SetDatabase`/`SetRedis`/`SetCipher`/`SetLogger` 即使 Provider 阶段也只替换 `Application` getter,不会重建已构造的下游组件(cache/queue/限流器/WS bus/cookie/session);需要整体切换请使用配置/`Options` 或在 Provider 内重建相关组件。
- **SetCache 与通知 dedup**:`SetCache` 传播到 JWT/RBAC/captcha/session/cron;通知 dedup 只在 Provider 未显式调用 `Notifier.SetDedupStore`(包括传 nil 关闭)时应用默认 cache,显式配置不会被后续 `SetCache`/Bootstrap 默认注入覆盖。
