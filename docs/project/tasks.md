# 开发计划

> 状态：已确认｜日期：2026-12-17
> 关联代码：各能力设计文档（[架构索引](../README.md)）
> 取代：无｜被取代：无

> 纪律：一片一次提交；每片只跑自己包的测试，收尾统一跑全量 `go build ./... && go vet ./... && go test ./...`。验收线是开工前就写得出的可执行命令，跑绿了才算完成。

> 关键约定（对应 [core-architecture.md](../architecture/core-architecture.md) §0 包分层）：
> - `Context` 便捷方法落在 `router/context_*.go`，由各能力任务**增量添加**，任务「文件」清单必须列出对应文件。
> - 中间件全部在 `middleware` 包、构造函数注入依赖；`bootstrap` 装配固定顺序。
> - 内置单例在 `bootstrap/bootstrap.go` 的 assemble 装配，各能力任务追加自己一行。
> - 命令唯一归属：serve/migrate/routes:list/key:generate → T8；new → T9；make → T9b；seed → T28。

## 依赖顺序

> 以各任务卡的「依赖」字段为准，此处只列阶段概览。

- **阶段 0 地基**：T1（组合根+扁平装配+访问器）、T2（配置）、T12（日志）——无跨阶段依赖。
- **阶段 1 数据**：T3（gorm/redis/gocache Provider）← T1/T2/T12；T29（gorm 二次封装 Model+Repository）← T3；T30（多数据源 Manager）← T3。
- **阶段 2 HTTP**：T4（Context 核心+Router）← T1/T2；T6（响应，含 router/context_response.go）← T4/T12；T5（鉴权）← T4/T6/T3；T7（WS）← T4/T5/T3；T27（CORS+限流+body_limit）← T4/T6/T3。
- **阶段 3 串联**：T8（bootstrap+assemble+优雅关闭+启动校验+健康检查+serve/migrate/routes:list/key:generate）← T1–T7；T9（脚手架 new）← T8；T9b（make 生成）← T9。
- **阶段 4 能力**（各自 Provider 追加 assemble 装配，需 T8 机制存在；能力逻辑依赖 T3 起）：T10→T11（存储）；T13→T14（队列）；T15←T13（事件）；T16←T3（加解密）；T17←T4（i18n，含 router/context_i18n.go）；T24←T17/T4/T6（验证，含 router/context_validate.go）；T18←T3/T12（定时）；T19→T19b（验证码）；T20→T21（短信）；T22→T23（邮件）；T25←T3/T16（会话，含 router/context_session.go）；T26←T25（CSRF）；T28←T3/T8/T9b（工厂/填充）；T31←T12（HTTP 客户端）；T32←T4/T6/T3（testutil）；T33←T17/T4/T26（视图）；T34←T4/T3（路由增强）；T35←T33（vite）。

---

## 阶段 0 · 地基

### T1 组合根 + 扁平装配 + Provider func

- **行为**：`NewApplication(name, version)` 建立组合根；`Application` 字段不导出、能力单例为具体字段（db/cache/redis/jwt/authorizer/filesystem），bootstrap 装配期 `SetXxx` 写入、运行期只读；公共访问器（`Router/Config/Logger/DB/Database/Cache/Redis/JWT/Authorizer/Filesystem`）；业务 `Provider` 为 `func(app *Application) error`。
- **文件**：`app.go`、`app_{db,cache,redis,auth,filesystem}.go`、`support/{identity.go,keys.go}`
- **依赖**：—
- **验收线**：`go test ./... -run 'TestNewApplication|TestProvider'` 全绿，且 `go build ./...` 通过
- **状态**：已实现

### T2 配置加载

- **行为**：viper 加载「代码默认值 → `config.toml` → `AXON_` 环境变量覆盖」→ 反序列化 `config.Config`；格式固定 TOML；`--config` 指向其它路径；默认值逐叶子键 `SetDefault`。
- **文件**：`config/config.go`（`Config` 及全部子结构 + `defaults()`）
- **依赖**：—
- **验收线**：`go test ./config -run 'TestLoadTOML|TestEnvOverride|TestDefaults|TestRejectOtherFormat|TestConfigPath'` 全绿
- **状态**：已实现

### T12 统一日志

- **行为**：`logger.Init` 构建全局 zap（`Debug/Info/Warn/Error/With/WithContext/Named/Sync`）；`RotateWriter` 按日 + 按大小分割（`compress`）；gorm 适配器（超 `slow_sql` 记 Warn，SQL 参数脱敏默认开）；gin 适配器（访问日志 + `gin.DefaultWriter` 重定向）；`request-id` 注入/提取；AccessLog 不记 Authorization/Cookie。
- **文件**：`logger/{logger.go,rotate.go,gorm.go,gin.go,context.go,config.go}`、`middleware/{accesslog.go,request_id.go}`
- **依赖**：T2
- **验收线**：`go test ./logger -run 'TestInit|TestRotate|TestGormAdapter|TestGinAdapter|TestMask|TestRequestID'` 全绿；手工触发一次慢 SQL + 一次请求，日志文件按 `max_size`/`daily` 正确分割、SQL 参数已脱敏
- **状态**：已实现

## 阶段 1 · 数据接入

### T3 gorm / redis / gocache Provider

- **行为**：`database` Provider 按 driver 拼 DSN 建 gorm 单例（连接池、zap 桥、goose 迁移引擎）；`redis` Provider 建 go-redis 单例；`cache` Provider 支持 memory/redis/ristretto/database（database 用 GORM 表 `cache_entries`、gob 值、TTL、原子锁、开发自动建表/生产 `axon migrate` 建表）；三个能力暴露构造函数，assemble 预热关键单例；连不上在装配时返回错误（不半启动）。
- **文件**：`database/{gorm.go,migrate.go}`、`cache/cache.go`、`redis/redis.go`
- **依赖**：T1、T2、T12
- **验收线**：`go test ./database -run 'TestNewGorm|TestMigrate|TestDSNBuild'` 与 `go test ./cache -run 'TestMemory|TestRedis'` 全绿；`database.NewGorm` 传错 DSN 立即返回错误（连接池报错不 panic）
- **状态**：已实现

### T30 多数据源 Manager

- **行为**：`database.Manager`（`default` + `connections.*`，懒实例化、`Validate` 校验全部连接并预热默认、`DB(name ...string)/Default/Names/From(ctx)/Transaction(ctx, fn)/Close`）；`Application.DB(name ...string)/Database()` 访问器。
- **文件**：`database/manager.go`
- **依赖**：T3
- **验收线**：`go test ./database -run 'TestManager|TestMultiConn'` 全绿；两个命名连接各自建连、`DB("reporting")` 命中对应库、`Names()` 返回全部连接名
- **状态**：已实现

### T29 gorm 二次封装（Model + Repository）

- **行为**：`database.Model` 基类（雪花 ID 生成 + `CreatedAt/UpdatedAt/DeletedAt` 软删）；`id_strategy` 可配（snowflake/auto，uuid 用独立 UUIDModel）；泛型 `Repository[T]`（Create/First/FirstByID/Find/Count/Update/Delete/Restore/ForceDelete/List/Transaction(ctx,fn)/DB 逃逸）；事务经 ctx 传播（`resolveDB`/`sameConn`）；`Query/ListResult`；命名策略单数表名。
- **文件**：`database/{model.go,repository.go,context.go}`
- **依赖**：T3
- **验收线**：`go test ./database -run 'TestModel|TestRepository|TestList|TestSoftDelete|TestTransaction|TestSnowflake|TestAuto|TestUUIDModel'` 全绿；软删后 `Find` 查不到、`Unscoped` 查得到、`Restore` 恢复
- **状态**：已实现

## 阶段 2 · HTTP 骨架

### T4 Context 核心 + Router 封装

- **行为**：`Context` 嵌入 `*gin.Context`（KV `Set/Get/MustGet` 随嵌入提升）+ 核心方法（`RequestID/Identity/HasScope/AddScope/QueryInt/QueryInt64/ParamInt64/QueryBool/Input/URL/RedirectToRoute`）；`Route` 元数据（`Auth/Permissions/Name/NoCSRF`）；链式 `r.GET(...).Auth().Perm(...)`；`buildChain`（mountContext → global → groups → route → auth/perm 工厂 → handler）；`sync.Pool` 复用 Context；`Router.Use/Group`；鉴权钩子 `SetAuthFactories`；`Routes()` 内省；`URLGenerator.To/ToAbsolute`（`Signed/Validate` 延后 T16）。
- **文件**：`router/{router.go,route.go,context.go,group.go,url.go}`
- **依赖**：T1、T2
- **验收线**：`go test ./router -run 'TestBuildChain|TestContextShare|TestRoutes|TestFluentAPI|TestURL|TestQueryInt|TestInput|TestScope'` 全绿
- **状态**：已实现

### T6 统一响应 + 错误 + Recovery

- **行为**：`http.Error`/`Response`/`Pagination`；错误码段位（`1xxxx` 框架/`2xxxx` 业务）+ HTTP 映射；`Context.Success/Fail/FailWithData/Paginate`（`router/context_response.go`）；`Recovery` 中间件捕获 panic → zap 记栈 → `ErrInternal` 信封（不泄漏堆栈）。
- **文件**：`http/{response.go,errors.go}`、`router/context_response.go`、`middleware/recovery.go`
- **依赖**：T4、T12
- **验收线**：`go test ./http -run 'TestResponse|TestErrorCode'` 与 `go test ./router -run 'TestContextResponse|TestPaginate'` 全绿；手工构造 panic 路由，响应 500 信封、日志含堆栈、响应体无堆栈
- **状态**：已实现

### T5 鉴权（JWT）+ 权限中间件

- **行为**：`JWTManager` 签发/解析/校验（算法白名单 HS、issuer/audience）；refresh 签发/刷新/撤销/登出/`RevokeAll`/滑动续期（存 gocache）；`Authorizer.Check(id *support.Identity, required []string)`（all-of + 单码 `|` any-of + 超管短路 + 租户限定 + 版本化缓存失效）；`middleware.AuthRequired/Require`（构造函数注入，经 `SetAuthFactories` 接入）；`support.Identity` + KV 注入。
- **文件**：`auth/{jwt.go,authorizer.go}`、`support/identity.go`、`middleware/auth.go`
- **依赖**：T4、T6、T3（refresh/权限查缓存）
- **验收线**：`go test ./auth -run 'TestJWT|TestRefresh|TestRevoke|TestRevokeAll|TestRBAC|TestAnyOf|TestSuperAdmin|TestTenant'` 与 `go test ./middleware -run 'TestAuth|TestRequire'` 全绿；无 token 访问 `.Auth()` 返回 401、权限不足 403、refresh 拿新 access、Revoke 后 refresh 失效
- **状态**：已实现

### T7 WebSocket

- **行为**：`Manager` hub（注册/广播/房间 `SendToRoom`）；双 goroutine 读写泵 + 心跳；Redis pub/sub 跨实例广播适配器（`WSConfig` 增加总线开关，单实例可关）；`Router.Upgrade` 纳入路由内省，升级前走 `Auth`（JWT 走 header/子协议，不放 query）。
- **文件**：`websocket/{manager.go,connection.go}`、`router/router.go`（Upgrade 扩展）
- **依赖**：T4、T5、T3（Redis pub/sub）
- **验收线**：`go test ./websocket -run 'TestHub|TestRoom|TestAuthUpgrade|TestPubSub|TestRoutes'` 全绿；用 `httptest` 起测试 server 验 `/ws`：无 token 被拒、带 token 广播收发正常；`Routes()` 能看到 WS 路由
- **状态**：已实现

### T27 CORS + 限流 + body 上限

- **行为**：`CorsConfig` 白名单/预检/`Access-Control-*` 头（`*`+AllowCredentials 启动期拒绝）；`RateLimitConfig` 固定窗口（memory/redis，Lua 原子）+ `ErrRateLimit`(429) + `Retry-After`（key 维度 ip/user/ip+user）；`middleware/body_limit.go` 实现 `server.max_body_bytes`（413）；纳入固定装配顺序。
- **文件**：`middleware/{cors.go,ratelimit.go,body_limit.go}`
- **依赖**：T4、T6、T3（redis 后端）
- **验收线**：`go test ./middleware -run 'TestCORS|TestRateLimit|TestTrustProxy|TestKeyBy|TestBodyLimit'` 全绿；跨域预检 204 + 正确 CORS 头；限流超限 429 + `Retry-After`；超 `max_body_bytes` 返回 413
- **状态**：已实现

## 阶段 3 · 串联

### T8 cobra 命令树 + bootstrap.Run + assemble + 优雅关闭 + 启动校验 + 健康检查

- **行为**：`bootstrap.Run` 8 步生命周期（含 `app.timezone`/`trusted_proxies` 设置）；`bootstrap/bootstrap.go` 的 assemble 按序构造阶段 0–2 的内置单例（config/logger/database/redis/cache/jwt/authorizer；crypt 由 T16 追加）；`OnClose(fn)`/`RegisterProbe(name,fn)` 通用挂接；优雅关闭（SIGINT/SIGTERM → Shutdown → 逆序 Close hook → `logger.Sync()`）；启动期安全校验（production 拒 AutoMigrate/log 驱动、CORS `*`+credential 冲突、缺 `app.key` 失败等）；cobra 根命令 + `serve/migrate/migrate:status/migrate:fresh/migrate:rollback/routes:list/key:generate`（`CommandProvider` 接口定义；migrate 基于 goose 单文件 Up/Down、status/fresh/rollback/迁移锁/生产 `--force`）；`/healthz` + `/readyz`（DB/Redis 探针）。
- **文件**：`bootstrap/bootstrap.go`、`cmd/{root.go,serve.go,migrate.go,routes.go,keygen.go}`
- **依赖**：T1–T7
- **验收线**：`go run ./cmd serve` 启动并监听、`routes:list` 打印含权限码路由表、`key:generate` 输出 `app.key` 与 `jwt.secret` 两个密钥、配置缺 DB 时 `serve` 立即报错退出、`Ctrl+C` 按序收尾（在途请求处理完、日志 flush、无 panic）、`GET /healthz` 200、DB 断连时 `GET /readyz` 503
- **状态**：已实现

### T9 脚手架生成器（new）

- **行为**：`axon new <module>` 从内嵌模板生成项目骨架（module 替换、完整注释 `config.toml`、`.env.example`、`README.md`、`main.go`、`app/{providers,middleware,configure}` + `app/routes/`（routes/web/api/ws）+ `app/console/`（hello/token/worker）、`internal/`（models/repositories/services/handlers/requests/events/listeners/jobs/notifications/policies/tasks，含 starter 示例）、`database/{factories,seeders}`、`locales/`、`public/`、`migrations/`（starter `00001_create_posts.sql`）、`views/`、`examples/`）；`go.mod` 带框架 + gofakeit 依赖（通用工具由框架内置 `util` 提供，不引入 lancet）；starter 视图 `views/home.html` + `views/prefs.html`（session/cookie/CSRF 表单），路由 `/`、`/prefs`、`/api/ping`、`/api/me`、`/api/echo`、`/ws`；starter 数据库链路 Post/Repository/Factory/Seeder；`token:issue` 演示 JWT 签发，`/api/me` 需 `.Auth()`；`new` 无参列模板。
- **文件**：`scaffold/templates/`、`cmd/new.go`
- **依赖**：T8
- **验收线**：`go run ./cmd new example.com/demo` → 进入 `go build ./...` 通过 → `go run . serve` 启动通过；生成目录含 `.env.example`/`public/`/`database/` 且 `go.mod` 含 gofakeit（不含 lancet）
- **状态**：已实现

### T9b make 命令（文件生成）

- **行为**：`axon make model/repository/handler/test/service/request/provider/command/middleware/event/listener/job/notification/policy/task/migration/factory/seeder` 十八类，项目目录内按模板生成单文件（`make provider`/`middleware` 生成 `package app`，`make command` 生成 `app/console`，`make repository` 生成 `internal/repositories` 仓储，`make test` 生成 handler 的 `testutil` 测试，`event/listener/job/notification/request/policy/task` 生成到 `internal/` 对应包并自动接线/可直接使用）；命名转换（snake→Pascal）+ model/event/request `--fields` 解析；非项目目录报错。
- **文件**：`scaffold/templates/make/`、`cmd/make.go`
- **依赖**：T9
- **验收线**：`axon make model User --fields "name:string age:int"` 生成 `internal/models/user.go` 且 `go build ./...` 通过；`axon make factory User` 生成 `database/factories/user.go`；非项目目录运行报错
- **状态**：已实现

## 阶段 4 · 能力模块（各自 Provider 追加 assemble 装配）

### T10 文件存储：接口 + 多盘 + local/s3

- **行为**：`Storage` 接口（`Put/Get/Delete/Exists/Stat/List/Copy/Move/URL/SignedURL/UploadURL` + `ErrUnsupported`）+ `Filesystem` 多盘（未配置盘懒实例化）+ local 驱动（`path.Clean` 防越界、固定 `./storage`）+ s3 驱动（`use_ssl`）；暴露构造函数，bootstrap assemble 追加装配（顺序见 core §2 表）。
- **文件**：`filesystem/{storage.go,filesystem.go,local.go,s3.go}`、`bootstrap/bootstrap.go`（追加）
- **依赖**：T3、T8（assemble 机制）
- **验收线**：`go test ./filesystem -run 'TestLocal|TestS3|TestPathTraversal|TestDiskSwitch|TestURL|TestSignedURL|TestUnsupported|TestCopyMove'` 全绿
- **状态**：已实现

### T11 云存储驱动 oss/cos/obs/kodo

- **行为**：四云驱动，统一 `PutOption`；`domain` 自定义绑定域名；无 AK 时 mock。
- **文件**：`filesystem/{oss.go,cos.go,obs.go,kodo.go}`
- **依赖**：T10
- **验收线**：`go test ./filesystem -run 'TestOSS|TestCOS|TestOBS|TestKodo'`（mock）全绿；有 AK 对真实桶 Put/Get/Delete 往返一次
- **状态**：已实现

### T13 消息队列：接口 + 重试/死信 + redis

- **行为**：`Queue` 接口 + 统一重试/死信 + 消费循环 panic 恢复 + `WithDelay` 选项（redis sorted set 延迟）+ redis Streams 驱动（消费组、ack、框架自增 Attempts 重试）；驱动接口注入（`Driver` + `Options.QueueDrivers`）。
- **文件**：`queue/{queue.go,retry.go,redis.go,drivers.go}`、`app_queue.go`、`bootstrap/bootstrap.go`（追加）
- **依赖**：T3、T8
- **验收线**：`go test ./queue -run 'TestRedis|TestRetryDLQ|TestAck|TestDelay'` 全绿
- **状态**：已实现

### T14 队列驱动 rocketmq/rabbitmq/nsq/database/sync

- **行为**：三驱动，`PublishOption/ConsumeOption` 收敛（Tag/RoutingKey/Delay/Concurrency）；NSQ 无延迟返回 `ErrUnsupported`；无实例降级内存 mock；追加 `database` 驱动（GORM 表 `queue_jobs`：开发自动建表、生产由 `axon migrate` 调 `EnsureDatabaseQueueTable` 幂等建表、`poll_interval` 轮询、条件 UPDATE 抢占 + lease 续租、ack 删除/重试回写/死信、`available_at` 延迟、`table` 可配）与 `sync` 开发模式（`Publish` 同步执行已注册 Consumer handler，handler error/panic 转 error 返回，无消费者报错，`WithDelay` 返回 `ErrUnsupported`，生产被 `CheckProduction` 拒绝）；`NewWithDeps` 注入 Redis/DB（`New` 兼容旧签名）。
- **文件**：`queue/{rocketmq.go,rabbitmq.go,nsq.go,memory.go,database.go,sync.go,drivers.go,cloud_test.go,database_test.go,sync_test.go}`、`config/{queue.go,defaults.go}`、`bootstrap/bootstrap.go`（`NewWithDeps` + `TestBootstrapDatabaseQueue`）
- **依赖**：T13
- **验收线**：`go test ./queue -run 'TestRocketMQ|TestRabbitMQ|TestNSQ|TestNSQUnsupported|TestDatabase|TestSync'` 全绿；有实例真连往返一次
- **状态**：已实现（mock/database/sync 全绿；RocketMQ/RabbitMQ/NSQ 真连往返未执行——本机无实例）

### T15 事件系统

- **行为**：`Dispatcher` `On/Emit/EmitAsync` + 有界 worker pool + panic 恢复 + `EmitQueue` 桥接；`Register(name, ctor)` 事件注册表 + JSON `type` 序列化 + 未知 type 进死信；assemble 装配（`WithQueue` 桥接 `<app>.events`）。
- **文件**：`event/{event.go,dispatcher.go,workerpool.go,queue_bridge.go}`、`app_event.go`、`bootstrap/bootstrap.go`（追加）
- **依赖**：T13
- **验收线**：`go test ./event -run 'TestEmit|TestEmitAsync|TestPanicRecover|TestQueueBridge|TestRegistry|TestUnknownType'` 全绿
- **状态**：已实现

### T16 加解密

- **行为**：`Cipher` AES-256-GCM/HMAC/`RandomBytes` + 密钥版本前缀 `v<N>:` + `AXON_APP_PREVIOUS_KEY` 临时轮换 + 缺 `app.key` 启动失败 + gorm `Encrypted` 落库；用户密码哈希独立使用 bcrypt 封装 `crypt.HashPassword`/`VerifyPassword`（不依赖 `app.key`）；assemble 装配 + `crypt.SetDefault` 桥接。
- **文件**：`crypt/{cipher.go,encrypted.go}`、`app_crypt.go`、`bootstrap/bootstrap.go`（追加）、scaffold 模板（生成 `app.key`）
- **依赖**：T3
- **验收线**：`go test ./crypt -run 'TestCipher|TestEncrypted|TestHashPassword|TestVerifyPassword|TestRandom|TestRotation|TestMissingKey'` 全绿；gorm 模型 `Encrypted` 字段落库为密文、读出为明文；旧版本前缀密文可回读
- **状态**：已实现

### T17 本地化

- **行为**：i18n Manager（`T`/`TLang` 非 HTTP 渠道 + 复数 Count 约定）+ `middleware/lang.go` 语言解析（`?lang=` → `Accept-Language` → 默认）+ `Context.T/Lang/SetLang`（`router/context_i18n.go`）+ 错误码 `MsgID` 本地化（`c.Fail`）+ 缺语言文件启动失败；assemble 装配 + `Router.SetI18n`。
- **文件**：`i18n/i18n.go`、`router/{context_i18n.go,context_response.go,router.go}`、`middleware/lang.go`、`app_i18n.go`、`bootstrap/bootstrap.go`（追加）
- **依赖**：T4、T6
- **验收线**：`go test ./i18n -run 'TestT|TestPlural|TestLangResolve|TestTLang|TestMissingLocale'` 与 `go test ./router -run 'TestContextI18n'` 全绿；请求带 `Accept-Language: en` 返回英文文案；`c.Fail` 按 `MsgID` 本地化
- **状态**：已实现

### T18 定时任务

- **行为**：`Scheduler` `Add/Start/Stop` + Redis 分布式锁（owner token + `SetNX` 抢锁 + Lua 续期 + compare-and-delete 释放；经 `cache.AtomicLockStore` 能力走 gocache 后端）+ panic 恢复 + 执行耗时日志；`OnClose` 注册 Stop、`RegisterProbe("cron")` 注册；`serve` 启动、assemble 装配（生产启用锁要求 cache driver=redis 或 database，非生产对 memory/ristretto 告警）。
- **文件**：`cron/{scheduler.go,lock.go}`、`cache/{atomic.go,redis.go,memory.go,ristretto.go}`、`app_cron.go`、`bootstrap/{bootstrap.go,serve.go}`（追加）
- **依赖**：T3、T12、T8（OnClose/Probe）
- **验收线**：`go test ./cron -run 'TestAdd|TestLock|TestPanicRecover|TestRenew|TestRelease'` 全绿；双实例并发跑同一任务只执行一份
- **状态**：已实现

### T19 验证码 image 模式

- **行为**：`Captcha` 接口 + image 模式（base64Captcha，digit/char/math/audio）+ gocache Store（`cache.CacheInterface` 适配 `base64Captcha.Store`）+ 一次性原子消费（`GetAndDelete`）；assemble 装配。
- **文件**：`captcha/{captcha.go,image.go}`、`app_captcha.go`、`bootstrap/bootstrap.go`（追加）
- **依赖**：T3
- **验收线**：`go test ./captcha -run 'TestImage|TestVerify|TestOneTime|TestAtomic'` 全绿（`GetAndDelete` 原子消费）
- **状态**：已实现

### T19b 行为验证码 behavior 模式

- **行为**：behavior 模式（go-captcha v2：slide/drag/click/rotate）+ 偏移容差校验（`tolerance`）+ 一次性原子消费（`GetAndDelete`）；内嵌 go-captcha-assets 资源；答案格式：slide `x`/`x,y`、drag `x,y`、click `x0,y0,...`、rotate 角度。
- **文件**：`captcha/{behavior.go,behavior_test.go}`、`captcha/captcha.go`（New 分派）
- **依赖**：T19
- **验收线**：`go test ./captcha -run 'TestBehaviorSlide|TestBehaviorDrag|TestBehaviorClick|TestBehaviorRotate|TestBehaviorVerify'` 全绿
- **状态**：已实现

### T20 短信：接口 + 驱动接口注入 + log

- **行为**：`Sender` 接口 + `SendRequest`/`SendResult` + `Driver` 接口注入（`Options.SmsDrivers`）+ log 驱动（写入统一日志，生产 `app.env=production` 拒绝启动，`CheckProduction`）；assemble 装配。
- **文件**：`sms/{sms.go,log.go,sms_test.go}`、`app_sms.go`、`bootstrap/{bootstrap.go,options.go}`（追加）
- **依赖**：T3、T12
- **验收线**：`go test ./sms -run 'TestLog|TestRegistry|TestProdRejectLog'` 全绿
- **状态**：已实现

### T21 短信云驱动 aliyun/tencent/huawei

- **行为**：三驱动（阿里云 dysmsapi v4 / 腾讯云 SMS / 华为云 smsapi v1），字段归一（`SendRequest` 的 Params/ParamsMap、Sign 优先级、回执统计）；驱动 Open 校验必需凭证；阿里云命名模板变量要求 `ParamsMap`（顺序 `Params` 报错），华为签名取 `request.Sign`/`[sms] default_sign`（`sign_id` 非签名内容不参与）。
- **文件**：`sms/{aliyun.go,tencent.go,huawei.go,cloud_test.go}`、`sms/sms.go`（默认驱动 + 归一 helper）
- **依赖**：T20
- **验收线**：`go test ./sms -run 'TestAliyun|TestTencent|TestHuawei'`（mock）全绿；有 AK 真发一条
- **状态**：已实现（mock 全绿；无 AK 真发未执行——本机无厂商凭证）

### T22 邮件：接口 + 驱动接口注入 + smtp/log

- **行为**：`Mailer` 接口 + `Driver` 接口注入（`Options.MailDrivers`）+ smtp（go-mail，SSL/STARTTLS）+ log（写统一日志，生产 `CheckProduction` 拒绝启动）；`Message`/`Attachment` 归一（To/Cc/Bcc/Text/HTML/Attachments/Inline(cid 用 Filename)/ReplyTo/Headers）；assemble 装配。
- **文件**：`mail/{mail.go,smtp.go,log.go,mail_test.go}`、`app_mail.go`、`bootstrap/{bootstrap.go,options.go}`（追加）
- **依赖**：T3、T12
- **验收线**：`go test ./mail -run 'TestSMTP|TestLog|TestRegistry|TestProdRejectLog|TestMessage'` 全绿
- **状态**：已实现

### T23 邮件云驱动 aliyun/tencent/sendcloud

- **行为**：三驱动（阿里云 DirectMail / 腾讯云 SES / SendCloud HTTP API），`Message` 字段归一（From/To/Cc/Bcc/Text/HTML/Attachments/ReplyTo/Headers）；已知厂商限制：Aliyun SingleSendMail 不支持 Cc 与内联附件字节（显式报错），Tencent 走 `Simple` 直发正文，SendCloud 表单/multipart。
- **文件**：`mail/{aliyun.go,tencent.go,sendcloud.go,cloud_test.go}`
- **依赖**：T22
- **验收线**：`go test ./mail -run 'TestAliyun|TestTencent|TestSendCloud'`（mock）全绿；有 AK 真发一封
- **状态**：已实现（mock 全绿；无 AK 真发未执行——本机无厂商凭证）

### T24 表单验证

- **行为**：`Validator`（`Struct` 返回 `FieldError`（json/form tag 名）、`Translate(errs, lang)` 走 `validation.<tag>` i18n 消息、`Register(tag, fn, msgID)` 自定义规则）+ `Context.BindAndValidate`（ShouldBind JSON/Form → Struct → 失败 422 + `data` 本地化字段错误）；assemble 构造 + `Router.SetValidator`。
- **文件**：`validate/validate.go`、`validate/validate_test.go`、`router/{context_validate.go,context_validate_test.go,router.go}`、`app_validate.go`、`bootstrap/bootstrap.go`（追加）
- **依赖**：T17、T4、T6
- **验收线**：`go test ./validate -run 'TestStruct|TestTranslate|TestCustom'` 与 `go test ./router -run 'TestContextValidate'` 全绿；请求带非法字段返回 422 + 本地化字段错误
- **状态**：已实现

### T25 会话

- **行为**：`Session`（`Get/Set/Delete/Save/Destroy/Regenerate`）+ `Manager.From/Save` + `middleware/session.go` + `Context.Session`（`router/context_session.go`）+ gocache 后端 + TTL 滑动续期 + per-session 锁（本地互斥 + `cache.AtomicLockStore` 跨实例锁）增量合并（Set/Delete 记录 delta，Save 按字段合并避免并发丢更新；失效会话不复活）+ cookie 在响应写出前绑定；assemble 装配并注册固定中间件。
- **文件**：`session/{session.go,manager.go,session_test.go}`、`router/{context_session.go,context_session_test.go}`、`middleware/{session.go,session_test.go}`、`crypt/cipher.go`（包级 `Random`）、`app_session.go`、`bootstrap/bootstrap.go`（追加）
- **依赖**：T3、T16（crypt.Random 生成 ID）
- **验收线**：`go test ./session -run 'TestSetGet|TestDestroy|TestTTL|TestRegenerate|TestConcurrent'` 与 `go test ./router -run 'TestContextSession'` 全绿；两实例共享 redis 后端的会话互通
- **状态**：已实现

### T26 CSRF

- **行为**：`csrf.CSRF`（`Token` 64 位 hex + `Verify` 恒定时间比较）+ `middleware.CSRF`（Bearer 头豁免 + `Route.NoCSRF` 路由级 opt-out + 安全方法豁免 + token 存 session，header/表单双通道取 token，绑定 session ID 随 `Regenerate` 自动轮换）+ 无 session 写请求默认拒绝（fail closed）；assemble 在 Session 之后注册。
- **文件**：`csrf/{csrf.go,csrf_test.go}`、`middleware/{csrf.go,csrf_test.go}`、`support/keys.go`（`NoCSRFKey`）、`router/{route.go,router.go}`（`.NoCSRF()` 既有 + `NoCSRFKey` 标记注入）、`crypt/cipher.go`（`RandomHex`）、`bootstrap/bootstrap.go`（追加）
- **依赖**：T25
- **验收线**：`go test ./csrf -run 'TestPass|TestReject|TestSafeMethods'` 与 `go test ./middleware -run 'TestCSRFExempt|TestCSRFNoCSRF'` 全绿；无 token POST 403、带 token 通过、带 Bearer 头跳过
- **状态**：已实现

### T34 路由增强（借鉴 Laravel Go）

- **行为**：`Router.Resource`（7 CRUD 动作 + 自动 `.Name()` + `:id` 参数；Update 注册 PUT+PATCH；未设 handler 不注册；返回 `*ResourceRoute` 可链式 `.Auth()/.AuthOptional()/.Guard()/.Perm()/.Middleware()/.NoCSRF()`）+ `Router.Fallback`（未匹配 GET/HEAD 走 fallback；其它方法保持默认 404）+ `Router.UseBeforeRouting`（请求级预路由 + `SetMaxBodyBytes` 预解析限体 + panic recover）+ `middleware.MethodOverride`（POST 读取 query/form `_method`，白名单 PUT/PATCH/DELETE，路由匹配前改写；表单在改写前解析）+ `database.FromRoute`（读 route param → `FirstByID` 参数绑定查询，未找到 404，其它 DB 错误内部错误并携带 cause）。
- **文件**：`router/{route.go,router.go,resource_test.go}`、`middleware/{method_override.go,method_override_test.go}`、`database/{bind.go,bind_test.go}`、`bootstrap/bootstrap.go`（装配 MethodOverride）
- **依赖**：T4、T3（FromRoute 用 Repository）
- **验收线**：`go test ./router -run 'TestResource|TestFallback'` 与 `go test ./middleware -run 'TestMethodOverride'` 与 `go test ./database -run 'TestFromRoute'` 全绿；`Resource` 注册出 7 个 CRUD 动作 / 8 条方法路由（Update 同时 PUT+PATCH）、`_method=DELETE` POST 命中 Destroy、`FromRoute` 找不到返回 404
- **状态**：已实现

### T36 授权策略 Policy

- **行为**：`Policy` 接口（`Authorize(id, action, resource)`）+ `RegisterPolicy(resource, policy)`（按资源类型名小写归一注册/替换/nil 注销，读写锁保护）+ `auth.Can(id, authorizer, action, resource)`（nil identity 直接拒绝；按资源 Go 类型名（指针解引用）查找 Policy 优先判资源级；无 Policy 回退 `authorizer.Check(id, []string{action})`）+ `Context.Can(action, resource)`（读 KV `support.Identity` 与 bootstrap 注入的 `authorizer`，未登录/缺 authorizer 返回 false）。
- **文件**：`auth/{policy.go,policy_test.go}`、`router/{context_auth.go,context_auth_test.go}`、`bootstrap/bootstrap.go`（services 注入 `authorizer`）
- **依赖**：T5（auth/Authorizer）
- **验收线**：`go test ./auth -run 'TestPolicy|TestCan|TestFallbackRBAC'` 与 `go test ./router -run 'TestContextCan'` 全绿；有 Policy 的资源级判定命中、无 Policy 回退权限码、未登录返回 false
- **状态**：已实现

### T37 分布式锁

- **行为**：`lock.New(cache, name, ttl)` + `Lock.Acquire/Renew/Release/Do`（经 `cache.AtomicLockStore`：SET NX 抢锁 + owner 校验续期/释放；`Do` 自动续期心跳、defer Release（含 panic）、竞争失败返回 `ErrNotAcquired`）；无 AtomicLockStore 后端/非法参数返回错误；cron scheduler 改用 `lock.Lock` 并删除内部 jobLock。
- **文件**：`lock/{lock.go,lock_test.go}`、`cron/scheduler.go`（重构，删除 cron/lock.go）
- **依赖**：T3（cache）
- **验收线**：`go test ./lock -run 'TestAcquire|TestRenew|TestRelease|TestDo|TestOwnerGuard'` 全绿；锁过期被抢后原 owner 无法误删/误续；Do 内 panic 也会 Release
- **状态**：已实现

### T38 通知（多通道）

- **行为**：`Notifier` + `Notification` 接口 + 多通道分发（mail/sms/ws，单通道失败隔离：失败通道记日志继续，最终 `errors.Join` 聚合返回）+ `SendAsync`（序列化为队列消息发到 `notifications` topic，只调用请求通道的 accessor）+ `Handle`/`Consume`（队列消费者处理异步通知）；websocket `Manager.SendToUser(userID, data)`（本地按连接 Identity 匹配 + bus Message.User 跨实例）；assemble 顺序 websocket(#21) -> notification(#22)。
- **文件**：`notification/{notification.go,notification_test.go}`、`websocket/{manager.go,bus.go,manager_user_test.go}`、`app_notification.go`、`app_websocket.go`、`bootstrap/bootstrap.go`（追加）
- **依赖**：T22、T20、T7、T13（mail/sms/ws + queue 异步）
- **验收线**：`go test ./notification -run 'TestSend|TestMultiChannel|TestFailIsolate|TestAsync'` 全绿；某通道失败其余通道仍投递、聚合 error 返回
- **状态**：已实现

### T39 追踪（OTel）

- **行为**：`tracing.Init(config.TracingConfig)`（SDK TracerProvider + OTLP gRPC exporter，`sample_ratio` 校验/`TraceIDRatioBased` 采样；`enabled=false` 安装 no-op provider 且 hooks 直接返回不包装）+ 四埋点：`middleware.Tracing` gin server span（提取 W3C traceparent、span 属性带 `request_id`、5xx Error 状态）、`tracing.OnGorm(*gorm.DB)`（create/query/update/delete/row/raw 回调 span + SQL/rows/error）、`tracing.OnHTTPClient(*http.Client)`（transport client span + traceparent/request-id 注入）、`tracing.OnQueue(queue.Queue)`（publish/consume span + header traceparent 传播，返回包装后的 Queue）；`logger.WithContext` 输出 `trace_id`（span context 存在时）与 `request_id`；bootstrap 在 logger 后初始化 tracing（close hook 最后关闭）、启用时注册 gin 中间件、assemble 包装 queue、providers 后对 gorm 连接与 queue 调 hooks。
- **文件**：`tracing/{tracing.go,gorm.go,http.go,queue.go,tracing_test.go}`、`middleware/{tracing.go,tracing_test.go}`、`logger/{context.go,context_trace_test.go}`、`bootstrap/bootstrap.go`、`docs/architecture/{tracing.md,middleware.md,core-architecture.md}`
- **依赖**：T12（logger）
- **验收线**：`go test ./tracing -run 'TestInit|TestDisabled|TestSample'` 全绿；`enabled=false` 时 no-op 零开销；span 带 trace_id 且与 request-id 关联
- **状态**：已实现

### T35 Vite 资产管线

- **行为**：`vite.New(config.ViteConfig)` 归一默认值（`./public`、`build`、`hot`）；`Vite.IsHot()` 检测 `public/hot`；`Vite.Tags(entries ...string) template.HTML` dev 模式输出 `@vite/client` + dev server `<script type="module">`/CSS `<link rel="stylesheet">`，prod 模式读 `public/build/.vite/manifest.json`（回退 `manifest.json`）并按 `imports` 依赖图递归生成 CSS `<link rel="stylesheet">` / `<link rel="modulepreload">` / 入口 `<script type="module">`（去重、循环防护、CSS 入口只出样式、HTML 属性转义、manifest `mtime/size` 缓存；manifest 错误记日志返回空 HTML）；`view.ViteFuncs(tagger)` 将 `asset()` 模板函数委托给 `Vite.Tags`，bootstrap 在 `vite.enabled=true` 时注入。
- **文件**：`vite/{vite.go,vite_test.go}`、`view/{render.go,view_test.go}`（`ViteFuncs` + 测试）、`bootstrap/{bootstrap.go,bootstrap_test.go}`（装配 + `TestBootstrapViteAsset`）
- **依赖**：T33
- **验收线**：`go test ./vite -run 'TestHot|TestManifest|TestTags'` 全绿；有 hot 文件时 `Tags` 输出 dev server 脚本、无 hot 时读 manifest 输出 hash 标签
- **状态**：已实现

### T33 视图渲染

- **行为**：`view.Renderer`（`New(dir, funcs)` 递归加载 `*.html`/`*.tmpl`；共享模板 + 每页隔离 clone 支持多页 `{{define "content"}}` 与 `{{define "base"}}`/`{{block}}` 布局；`Render(name,data)` 按模板名/文件别名执行，`RenderWith(...,*view.Request)` 提供请求态；内置函数 `t/url/csrf/method_field/asset`，调用方 funcs 可覆盖）+ `Context.Render(name, data)`（`router/context_view.go`，从 KV `support.ViewKey` 取 renderer，传入当前语言/URLGenerator/session CSRF token，缓冲后以 `text/html` 输出，渲染失败返回 `ErrInternal` 500 信封）+ assemble 在存在 `view.dir` 时装配（缺失目录跳过，API-only 应用可无视图）。
- **文件**：`view/{render.go,view_test.go}`、`router/{context_view.go,context_view_test.go}`、`app_view.go`、`bootstrap/bootstrap.go`
- **依赖**：T17、T4、T26（i18n/router/csrf 的模板函数）
- **验收线**：`go test ./view -run 'TestRender|TestFuncs|TestLayout'` 与 `go test ./router -run 'TestContextView'` 全绿；`c.Render` 输出含 `{{t "xx"}}`/`{{csrf}}`/`{{url}}` 的渲染结果
- **状态**：已实现

### T32 testutil 测试辅助

- **行为**：`testutil.NewApp(t, opts...) *App`（`App` 类型 + Go 不允许同名构造函数；轻量 router + 全局 `WithAuth` 身份注入中间件（`.Perm()`-only 路由也可见）+ 默认 auth/permission stub + `WithConfig`（base URL、`support.ConfigKey` KV、`Server.MaxBodyBytes` 生效 BodyLimit）/`WithMiddleware`/`WithAuthFactory` 注入）+ `App.GET/POST/PUT/DELETE` + `Request.WithAuth/WithHeader/WithJSON/Do`（身份经 request context 注入，绕过 JWT；WithJSON 设置/保留 Content-Type）+ `Response.AssertStatus/AssertCode/JSON`（统一信封 code 字段必需，含 0）+ `TestDB(t, opts...)`（每测试唯一 sqlite shared-cache 内存库 + 单连接池防 SQLITE_LOCKED、`WithModels` AutoMigrate、`WithMigrations` 版本迁移（goose 单文件 SQL，空目录跳过）、`WithConnection` 显式覆盖、Cleanup 关闭连接）。底层 httptest；非运行时 Provider。
- **文件**：`testutil/{app.go,request.go,response.go,db.go,testutil_test.go}`、`docs/architecture/testing.md`（构造函数名同步）
- **依赖**：T4、T6、T3（router/响应/database）
- **验收线**：`go test ./testutil -run 'TestApp|TestRequest|TestWithAuth|TestAssert|TestDB'` 全绿；`WithAuth` 注入身份后 `.Auth()` 路由通过、`AssertCode` 断言业务错误码
- **状态**：已实现

### T31 HTTP 客户端（resty 封装）

- **行为**：`httpclient.New(cfg, log)` 封装 resty：默认超时 10s/连接 3s、连接池(MaxIdleConns/PerHost)、TLS `skip_verify`+最低 TLS1.2、指数退避重试（`retry`/`retry_wait`/`retry_max_wait`，默认仅幂等 GET/HEAD/PUT/DELETE + 408/429/5xx，超时/取消不重试，POST/PATCH 经 `R(ctx).AddRetryCondition` 显式开启）、JSON 便捷 `Get/Post/Put/Delete`（非 2xx 返回 `*httpclient.Error` 含 status + body 摘要）、request-id 从 ctx 透传 `X-Request-ID`、debug 日志（URL query 脱敏/不含 body 与敏感头）、`R(ctx)` 逃逸口、`HTTPClient()`/`CloseIdleConnections()`；`Application.HTTPClient()` 访问器；assemble 在 filesystem 后构造、close hook 释放空闲连接，providers 后启用 tracing 时挂 `tracing.OnHTTPClient`。
- **文件**：`httpclient/{client.go,client_test.go}`、`app_httpclient.go`、`app.go`、`bootstrap/{bootstrap.go,bootstrap_test.go}`
- **依赖**：T12、T8
- **验收线**：`go test ./httpclient -run 'TestGet|TestPost|TestRetry|TestTimeout|TestRequestID|TestEscapeHatch|TestSkipVerify'` 全绿；超时返回错误不卡死；request-id 头随 ctx 透传；非 2xx 返回错误
- **状态**：已实现

### T28 工厂与数据填充

- **行为**：`factory` 泛型工厂：`Define[T](name,build)` + `(*Definition[T]).State(name,apply)` + `Make/WithSeed/WithState/WithOverrides` 确定性（`gofakeit.New(seed)`；Count 用同一 faker 产生确定性序列）+ `Create/Count`（GORM 落库；无 error 返回签名下缺失定义/类型不匹配/落库失败 panic 并带上下文）；`seed` 有序注册表：`Seeder{Run(ctx) error}` + `Register`（同名原位替换）+ `Run(ctx, only...)`（仅支持逗号分隔 names，未知 name 先校验全部失败，按注册顺序执行，首错中止包装）；`bootstrap.NewRootCommand` 内置 `seed` 命令（`--only`/`--force`，生产无 `--force` 拒绝，懒 boot）；`make factory/seeder` 模板改为可编译骨架（`factory.Define` + gofakeit / `seed.Register` + `Run(context.Context) error`）。
- **文件**：`factory/{factory.go,factory_test.go}`、`seed/{seeder.go,seeder_test.go}`、`bootstrap/{seed.go,run.go,run_test.go}`、`scaffold/templates/make/{factory.go.tmpl,seeder.go.tmpl}`、`scaffold/make_test.go`
- **依赖**：T3、T8（根命令）、T9b（make factory/seeder 模板）
- **验收线**：`go test ./factory -run 'TestDefine|TestMake|TestCreate|TestCount|TestState|TestSeed|TestOverride'` 全绿；`axon make factory User` 生成可编译文件；`axon seed --only users` 跑通一个 seeder；production 无 `--force` 拒绝执行
- **状态**：已实现

---

### T40 业务 Cookie 封装

- **行为**：`cookie.Manager` + `[cookie]` 配置（path/domain/secure/http_only/same_site/max_age，默认 `/`、`http_only=true`、`lax`、`max_age=0`）；提供 `Get/Set/Delete`（单次 `WithPath/WithDomain/WithMaxAge/WithHttpOnly/WithSecure/WithSameSite` 覆盖、同名 Set-Cookie 去重、删除用 Max-Age=-1+过期时间）、`SetSigned/GetSigned`（HMAC-SHA256 恒定时间校验）与 `SetEncrypted/GetEncrypted`（复用 `crypt.Cipher` AES-GCM 与密钥版本轮换）；篡改/缺失/错密钥返回缺失；配置启动校验（same_site 仅 lax|strict|none，none 要求 secure=true，max_age≥0）；bootstrap 在 cipher 后装配，`Application.Cookie()` 访问器，`router.Context.Cookies()` 通过 KV `support.CookieKey` 请求注入；不改 session cookie 行为。
- **文件**：`cookie/{cookie.go,cookie_test.go}`、`config/{cookie.go,config.go,defaults.go,config_test.go}`、`app.go`、`app_cookie.go`、`router/{context_cookie.go,context_cookie_test.go}`、`support/keys.go`、`bootstrap/{bootstrap.go,bootstrap_test.go}`
- **依赖**：T2(config)、T16(crypt)
- **验收线**：`go test ./cookie ./config` 与 `go test ./router -run TestContextCookies`、`go test ./bootstrap -run 'TestBootstrapCookie|TestBootstrapRejectsInvalidCookieConfig'` 全绿；默认属性/覆盖/去重/删除/签名篡改/加密与错密钥/无 cipher/Context 注入/非法配置均覆盖
- **状态**：已实现

---

### T41 脚手架可用性与异步 worker

- **行为**：生成项目新增 `README.md`（quickstart/make 表/能力速查）与完整注释版 `config.toml`（覆盖 queue/cron/storage/mail/sms/session/csrf/cors/ratelimit/tracing 等）；starter 增加 `/prefs` web 表单（session+cookie+CSRF）、`internal/requests.EchoRequest`、`internal/events`/`internal/listeners` 注册表与 `UserRegistered` 示例、`internal/jobs` 注册表与 `demo` job、`internal/policies`/`internal/tasks` 注册表；`app/console/worker.go` 并发消费 `<app>-events` 事件桥、notifications、注册 jobs，支持 SIGINT/SIGTERM 优雅退出；`make middleware` 改为 `app/middleware_<name>.go` (`package app`)；新增 make 模板 event/listener/job/notification/request/policy/task；`internal/events`/`internal/listeners`/`internal/tasks` 由 `app/providers.go` 绑定，`internal/policies`/`database/factories`/`database/seeders` 由 blank import + init 注册，`internal/jobs` 由 `worker` 命令导入并通过 `Snapshot()` 消费。
- **文件**：`scaffold/templates/{README.md.tmpl,config.toml.tmpl,app/console/worker.go.tmpl,app/providers.go.tmpl,views/prefs.html.tmpl,internal/…}`、`scaffold/templates/make/*.go.tmpl`、`scaffold/{make.go,scaffold.go,make_test.go,scaffold_test.go}`、`cmd/make.go`、`docs/architecture/scaffold.md`、`docs/architecture/framework-overview.md`
- **依赖**：T9、T9b、T13/T15/T38（queue/event/notification）
- **验收线**：`go test ./scaffold` 全绿；生成项目 `go build ./...` 通过；`routes:list` 含 `/prefs`；web `/prefs` GET/POST CSRF+session+cookie 流程通过；`worker` 启动日志含 jobs 并在 SIGTERM 后退出码 0；`make event/listener/job/notification/request/policy/task/middleware` 后 `go build ./...` 通过
- **状态**：已实现

---

### T42 能力使用手册与生成项目示例包

- **行为**：新增 `docs/manual/` 按能力拆分的能力使用文档(索引 README + bootstrap-config/http/auth/session/csrf/cookie/cache-redis-lock/queue/event/worker/notification/mail/sms/database/factory-seed/storage/httpclient/captcha/websocket/cron/crypt/validate/i18n/view-vite/logger-tracing/testing/cli-scaffold 共 28 篇;每篇含配置、使用步骤、示例代码、文件位置、注意事项与架构契约链接);生成项目新增 `examples/` 可编译示例包(auth/cache/crypto/notification/queue_event/cron/storage_http/captcha_ws/validation/database/mail_sms/i18n)及 `internal/notifications/welcome.go` starter;生成 README 增加目录说明与 `examples/` 文件对照表。
- **文件**：`docs/manual/*.md`、`docs/README.md`、`scaffold/templates/examples/*.go.tmpl`、`scaffold/templates/internal/notifications/welcome.go.tmpl`、`scaffold/templates/README.md.tmpl`、`scaffold/scaffold_test.go`、`docs/architecture/{scaffold.md,framework-overview.md}`
- **依赖**：T9、T41
- **验收线**：`go test ./scaffold` 全绿;生成项目 `go build ./...` 通过且包含 `examples/*.go`、`internal/notifications/welcome.go`;README 示例表与文件一一对应;`docs/manual/` 按能力拆分且全部可从 `docs/manual/README.md` 与 `docs/README.md` 可达
- **状态**：已实现

---

### T43 模板缺口补齐（auth / database / ws / make 扩展）

- **行为**：生成项目新增受 `.Auth()` 保护的 `GET /api/me` 与 `token:issue` 演示签发命令(production 无 `--force` 拒绝);新增 starter 数据库链路(`internal/models/post.go`、`internal/repositories/post.go`、`migrations/00001_create_posts.sql`、`database/factories/post.go`、`database/seeders/post.go`、`AppServiceProvider` 注入 DB);新增受保护 `GET /ws`;新增 `examples/{database,mail_sms,i18n}.go` 并在 README 对照表登记;`make repository`(先生成 model)与 `make test`(先生成 handler)扩展至 18 类,`makeData` 增加 Module、kindSpec 增加 suffix。后续模板将业务装配拆为 `provider_*.go` 的 `ServiceProvider` 并由 `app/providers.go` 的 `providerList(...)` 聚合。
- **文件**：`scaffold/templates/{app/routes/api.go.tmpl,app/routes/ws.go.tmpl,app/console/token.go.tmpl,internal/handlers/auth.go.tmpl,internal/models/post.go.tmpl,internal/repositories/post.go.tmpl,migrations/00001_create_posts.sql.tmpl,database/factories/post.go.tmpl,database/seeders/post.go.tmpl,examples/database.go.tmpl,examples/mail_sms.go.tmpl,examples/i18n.go.tmpl,make/repository.go.tmpl,make/test.go.tmpl,app/providers.go.tmpl,README.md.tmpl}`、`scaffold/{make.go,scaffold_test.go,make_test.go}`、`cmd/make.go`、`docs/manual/*.md`、`docs/architecture/{scaffold.md,framework-overview.md}`
- **依赖**：T9、T9b、T42
- **验收线**：`go test ./scaffold` 全绿;生成项目 `go run . migrate && go run . seed` 成功;`token:issue` 签发 token 访问 `/api/me` 为 200、无 token 为 401;`make model/repository/handler/test` 后 `go mod tidy && go test ./...` 通过
- **状态**：已实现

---

## 阶段 5 · 两轮架构审查整改（T44–T68）

> 整改纪律：不新增业务能力；每个任务一个提交；只修改任务「文件」清单；先补回归测试再改实现；必须修复项完成后再进入建议修复项。严禁把多个无关模块合入同一任务。
>
> 任务标记：`必须修复`（P0/P1 正确性、安全、数据或阻塞性缺陷）；`建议修复`（P2/P3 可维护性、边界和文档）；`暂时不需要修改` / `需要未来版本再考虑` 见阶段末清单。
>
> 当前进度：T44–T68 已完成。

### 任务分类总览

| 任务 | 标记 | 依赖 | 来源问题 |
|---|---|---|---|
| T44 本地存储对象根隔离 | 必须修复 · P0 | — | F-01 / I-2 |
| T45 生成项目独立构建与版本解析 | 必须修复 · P0 | — | I-1 / D-1 / F-29 |
| T46 Bootstrap 启动校验与全局运行环境回滚 | 必须修复 · P1 | — | I-3 / F-03 / D-2 |
| T47 Logger 并发初始化安全 | 必须修复 · P1 | — | I-5 / F-03 |
| T48 生命周期 hooks/probes 归属与健壮性 | 必须修复 · P1 | T46、T47 | I-4 / F-02 / F-21 |
| T49 默认 cipher 失败回滚 | 必须修复 · P1 | T48 | F-03 / D-2 |
| T50 Router 安全契约与路由校验 | 必须修复 · P1 | T4、T8、T48 | I-6 / I-7 / F-06 / F-07 / F-19 / D-7 |
| T51 Session 懒创建与持久化边界 | 必须修复 · P1 | T3、T25、T26 | I-9 / F-08 |
| T52 MethodOverride 请求体保留与预路由边界 | 必须修复 · P1 | T8、T27 | I-8 / F-09 |
| T53 限流预认证覆盖、键空间与故障策略 | 必须修复 · P1 | T27、T50 | F-10 |
| T54 生产安全校验基线 | 必须修复 · P1 | T2、T8、T46 | I-13 / F-18 / D-3 |
| T55 JWT Refresh 重放检测与并发撤销 | 必须修复 · P1 | T3、T5 | F-11 |
| T56 Redis Streams 队列 inflight 与保留策略 | 必须修复 · P1 | T3、T13、T14 | F-12 / P-1 |
| T57 Database queue lease 续租与失权取消 | 必须修复 · P1 | T3、T14 | F-13 / P-2 |
| T58 RabbitMQ 连接/确认/延迟队列可靠性 | 必须修复 · P1 | T14 | F-14 / P-4 |
| T59 Shutdown 期间 handler/WebSocket drain | 必须修复 · P1 | T8、T48 | F-15 / P-3 |
| T60 SMS 部分失败契约与 Notification dedup | 必须修复 · P1 | T20、T21、T38 | F-16 |
| T61 make policy 多词资源键一致性 | 必须修复 · P1 | T9b、T36 | I-10 / F-17 |
| T62 配置嵌套键大小写与 Section env 发现 | 建议修复 · P2 | T2 | I-11 / F-20 |
| T63 Cache 保留键空间、Clear 与后端值语义 | 建议修复 · P2 | T3、T25 | F-23 / P-7 |
| T64 WebSocket Origin、连接生命周期与 bus 边界 | 建议修复 · P2 | T7、T48 | F-24 / P-8 |
| T65 CLI 最小启动边界（migrate/seed/routes:list） | 建议修复 · P1 子项 | T8、T48 | I-12 / F-04 |
| T66 文档、任务索引与测试示例同步 | 建议修复 · P2 | T45、T61（其余文档变更随各任务入库） | D-4 / D-6 / F-30 |
| T67 Scaffold 生成事务与升级元数据 | 建议修复 · P2 | T9、T45 | F-29 / P-5 |
| T68 Provider 覆盖契约守卫与 SetCache 去重保护 | 建议修复 · P2 | T48、T49 | F-05 / P-6 / D-5 |

---

### T44 本地存储对象根隔离（必须修复 · P0）

- **来源**：F-01、I-2（本地对象目录与 SQLite/日志重叠）
- **行为**：将 `local` 驱动默认对象根从 `./storage` 改为独立目录（如 `./storage/objects`），保证默认 SQLite `storage/app.db`、日志 `./storage/logs/app.log` 不在对象可覆盖/删除范围内；不改变 `Storage` 公开接口；更新文档说明目录布局。不新增对象安全策略功能，只做目录隔离修复。
- **文件**：`filesystem/local.go`、`filesystem/regression_test.go`、`docs/manual/storage.md`、`docs/manual/database.md`、`docs/manual/configuration.md`、`docs/architecture/storage.md`、`docs/architecture/framework-overview.md`、`scaffold/templates/config.toml.tmpl`、`scaffold/scaffold_test.go`
- **依赖**：—
- **验收线**：`go test ./filesystem ./config ./scaffold` 全绿；默认 local 对象根与生成项目数据库/日志路径不重叠；`Put/Delete("app.db")` 不会命中数据库文件路径。
- **回归测试**：新增 `filesystem` 根目录隔离与相对路径测试；`scaffold` 断言生成配置中数据库/日志目录不在 local 对象根内。
- **状态**：已实现

### T45 生成项目独立构建与版本解析（必须修复 · P0）

- **来源**：I-1、D-1、F-29（`FrameworkVersion = "v0.1.0"` 不可解析、无 `go.sum`）
- **行为**：使生成项目的框架版本来自真实可发布的版本/构建注入，不再硬编码一个无法解析的版本；统一 CLI 输出、生成项目 README 与文档中的 `go mod tidy` 指引。未发布阶段必须给出与事实一致的本地 replace/模块代理指引；不新增框架业务功能。增加生成项目独立构建集成测试。
- **文件**：`scaffold/scaffold.go`、`scaffold/templates/go.mod.tmpl`、`scaffold/templates/README.md.tmpl`、`scaffold/scaffold_test.go`、`scaffold/integration_test.go`（新增）、`docs/manual/getting-started.md`、`docs/manual/cli-scaffold.md`、`README.md`、`docs/architecture/scaffold.md`
- **依赖**：—
- **验收线**：发布版本/本地文件 GOPROXY 模式下，`axon new` 后 `go mod tidy && go build ./... && go test ./...` 通过；CLI 输出与 README 指引和实际可用版本一致；不再出现 `unknown revision github.com/yekern/axon v0.1.0`。
- **回归测试**：新增临时目录端到端测试：`axon new → go mod tidy → go build ./... → go test ./...`；`go.mod` 版本与构建变量测试。
- **状态**：已实现

### T46 Bootstrap 启动校验与全局运行环境回滚（必须修复 · P1）

- **来源**：I-3、F-03、D-2（`applyEnv` 修改 `time.Local`/Gin mode 后校验失败不恢复）
- **行为**：将纯配置校验与全局运行环境应用分离；在任何 `time.Local`、Gin mode、数据库/日志全局修改之前建立失败清理或保存旧值；确保校验失败、`Configure` 失败和资源装配失败路径不改变原有全局状态；不重构整个全局服务容器。
- **文件**：`bootstrap/bootstrap.go`、`bootstrap/bootstrap_test.go`、`logger/logger.go`、`database/model.go`、`docs/manual/bootstrap-config.md`
- **依赖**：—
- **验收线**：`go test ./bootstrap -run 'TestBootstrap|TestValidate'` 全绿；用无效 `session`/时区配置触发失败后，`time.Local`、`gin.Mode`、日志/数据库全局状态与调用前一致；失败时不打开 DB/Redis。
- **回归测试**：在 `bootstrap/bootstrap_test.go` 增加启动前记录 `time.Local`/`gin.Mode`、失败后恢复断言；覆盖 `Configure` 失败和校验失败路径。
- **状态**：已实现

### T47 Logger 并发初始化安全（必须修复 · P1）

- **来源**：I-5、F-03（`logger.Init` 修改全局 `global/skip/stopFn` 无同步）
- **行为**：为 logger 全局状态添加同步或不可变快照替换，保证并发 `Init` 与 `L/Debug/Info/Warn/Error/With/Sync` 无数据竞争；保持现有日志格式、轮转、`Sync` 语义不变。
- **文件**：`logger/logger.go`、`logger/gin.go`、`logger/logger_test.go`
- **依赖**：—
- **验收线**：`go test -race ./logger -count=1` 全绿；并发 `Init` 与日志输出测试不再触发 DATA RACE；现有 `TestInit/TestRotate/TestGormAdapter/TestGinAdapter/TestMask` 全绿。
- **回归测试**：新增并发 `Init` + `Info` + `Sync` 的 `-race` 测试；重复初始化后 rotation 停止/重启测试。
- **状态**：已实现

### T48 生命周期 hooks/probes 归属与健壮性（必须修复 · P1）

- **来源**：I-4、F-02、F-21、D-2（全局 hooks/probes 被 `reset` 清空；panic/nil 无隔离）
- **行为**：将 close hooks 与 probes 归属到具体 `Application`/生命周期对象；`Bootstrap` 返回拥有独立的 hooks/probes 的应用；保留必要的包级兼容入口并明确其行为，禁止第二个 Bootstrap 静默清空存活应用的 hooks；拒绝 nil hook/probe，逐个 recover panic 并记录 stack，`/readyz` panic 返回失败/503 而非击穿连接；`logger.Sync` 独立执行；close hook LIFO 顺序保持不变。
- **文件**：`app.go`、`app_lifecycle.go`（新增）、`bootstrap/bootstrap.go`、`bootstrap/serve.go`、`bootstrap/bootstrap_test.go`、`bootstrap/serve_test.go`、`docs/architecture/core-architecture.md`、`docs/manual/bootstrap-config.md`、`docs/manual/http.md`
- **依赖**：T46、T47
- **验收线**：`go test ./bootstrap ./...` 中生命周期相关测试全绿；连续启动两个 Application 后，关闭其中一个不执行另一个的 hooks/probes；`OnClose(nil)`、hook panic、probe panic 均不影响剩余清理；`/readyz` 对 panic probe 返回 503 而非 panic。
- **回归测试**：新增多 Application hooks/probes 隔离测试；hook/probe panic/nil 测试；`RunCloseHooks` LIFO 顺序测试；serve shutdown 后 hook 执行测试。
- **状态**：已实现

### T49 默认 cipher 失败回滚（必须修复 · P1）

- **来源**：F-03、D-2（失败启动无条件 `crypt.SetDefault(nil)`）
- **行为**：记录本次启动安装前的 cipher 默认值，仅在本次启动成功安装且未被后续覆盖时回滚；不破坏已有运行实例的 `Encrypted` 字段加解密；不改变 `crypt.Cipher` 公开接口之外的能力。
- **文件**：`crypt/encrypted.go`、`bootstrap/bootstrap.go`、`bootstrap/bootstrap_test.go`、`crypt/regression_test.go`
- **依赖**：T48
- **验收线**：`go test ./crypt ./bootstrap` 全绿；先设置默认 cipher 后运行失败启动，原默认 cipher 仍可加解密；启动成功关闭时按所有权清理不误清其他实例 cipher。
- **回归测试**：新增默认 cipher 安装/失败回滚/成功关闭测试；并发 `Encrypted.Value/Scan` 与默认值切换的 `-race` 测试。
- **状态**：已实现

### T50 Router 安全契约与路由校验（必须修复 · P1）

- **来源**：I-6、I-7、F-06、F-07、F-19、D-7（`Raw` 静默绕过 Auth/Perm；Resource 重名；Build 惰性/panic）
- **行为**：
  1. 在 `Build`/`validateRoutes` 拒绝 `.Raw()` 与 `.Auth()/.Perm()/.Guard()`/route middleware 的组合，返回明确启动错误，不得静默丢弃安全元数据；
  2. 修正 `Resource` Update 生成重复 `photos.update` 命名（PUT/PATCH 使用唯一名或规范规则），并处理不同前缀同末段资源的命名冲突；
  3. 将路由构建变为 Bootstrap 明确的启动阶段：Gin 路由树冲突、缺 auth/perm 工厂返回 error，不在 serve 阶段 panic；`Handler()` 不再因提前调用冻结丢失 finalizeRouter 路由；
  4. 保持公开路由与 URL 生成的兼容行为，不新增路由功能。
- **文件**：`router/route.go`、`router/router.go`、`router/resource_test.go`、`router/router_test.go`、`router/regression_test.go`、`bootstrap/bootstrap.go`、`bootstrap/followup_test.go`、`docs/architecture/core-architecture.md`、`docs/manual/http.md`
- **依赖**：T4、T8、T48
- **验收线**：`go test ./router ./bootstrap` 全绿；`Raw+Auth/Perm/Guard/Middleware` 启动报错；`Resource{Update}` 在真实 Bootstrap 中可启动且 PUT/PATCH 均可用；`/users/:id` 与 `/users/:name` 路由冲突在 `Bootstrap` 返回错误而非 serve panic。
- **回归测试**：`router` 新增 Raw 安全组合/资源命名/路由冲突测试；`bootstrap` 新增 Resource Update 集成启动测试、重复名和路径冲突启动错误测试。
- **状态**：已实现

### T51 Session 懒创建与持久化边界（必须修复 · P1）

- **来源**：I-9、F-08（每个非 Raw 请求都创建/保存 session，POST `/api/echo` 和 404 均下发 Set-Cookie）
- **行为**：`Manager.From` 加载 session 时不写 cookie/不写存储；fresh 且未修改的 session 在 `Save` 时直接跳过；`Set/Delete/Regenerate/Destroy`、CSRF token 生成或显式 `Touch` 才标记 dirty 并持久化；保证同一请求内 `Session.Regenerate` 的 CSRF token 轮换与并发轮换保护不变。
- **文件**：`middleware/session.go`、`session/manager.go`、`session/session.go`、`middleware/csrf.go`、`middleware/session_test.go`、`middleware/csrf_test.go`、`middleware/method_override_test.go`、`session/session_test.go`、`router/context_view.go`、`docs/architecture/session.md`、`docs/manual/http.md`
- **依赖**：T3、T25、T26
- **验收线**：`go test ./session ./middleware -count=1` 全绿；无 cookie 的 GET `/api/ping`、404、未修改 API 请求不产生 `Set-Cookie`、不写 session cache；设置 session 值、Destroy、Regenerate 和 CSRF 表单流程仍保存/轮换正确。
- **回归测试**：新增“未触碰 session 不写缓存/不下发 cookie”“dirty 才保存”“并发轮换仍不覆盖新 cookie”测试；保留现有并发共享 Redis 测试。
- **状态**：已实现

### T52 MethodOverride 请求体保留与预路由边界（必须修复 · P1）

- **来源**：I-8、F-09（全局预处理吞掉无 `_method` 的 form body，multipart 预认证解析）
- **行为**：先检查 query 中的 `_method`；只有确认需要从 body 读取时才进行有界解析；解析前保存/解析后恢复 `req.Body` 与 `GetBody`，保证未改写请求的 handler 读到原始 body；避免在预路由阶段无条件调用 `ParseMultipartForm`（或改为显式 opt-in，默认不 spool）；保持 PUT/PATCH/DELETE 改写与 `BodyLimit` 行为。
- **文件**：`middleware/method_override.go`、`middleware/method_override_test.go`、`docs/manual/http.md`、`docs/architecture/middleware.md`
- **依赖**：T8、T27
- **验收线**：`go test ./middleware -run TestMethodOverride` 全绿；urlencoded POST（无 `_method`）handler 读到完整原 body；有 `_method` 时仍正确改写；multipart 大请求不会在鉴权/限流前无条件落盘；现有 CSRF/MethodOverride/BodyLimit 测试全绿。
- **回归测试**：新增原始 body 保留测试、query 优先测试、multipart 预算/不 spool 测试、BodyLimit 组合测试。
- **状态**：已实现

### T53 限流预认证覆盖、键空间与故障策略（必须修复 · P1）

- **来源**：F-10（`user/ip+user` pre-auth abort 绕过；后端错误 fail-open；key 缺 tenant/guard）
- **行为**：所有限流模式都安装 pre-auth IP fallback；CSRF/413/权限拒绝路径计入 fallback 计数；认证成功后按 user 维度计数且避免重复计数；user/ip+user key 纳入 Guard/TenantID 并做不可碰撞编码；明确认证路径的后端故障 fail-closed 策略（或提供既有的安全默认策略，不新增无关功能）。不改变现有 CORS/CSRF 顺序。
- **文件**：`middleware/ratelimit.go`、`middleware/csrf.go`、`middleware/auth.go`、`middleware/body_limit.go`、`middleware/ratelimit_internal_test.go`、`router/router.go`、`bootstrap/bootstrap.go`、`bootstrap/followup_test.go`、`docs/manual/http.md`、`docs/architecture/middleware.md`
- **依赖**：T27、T50
- **验收线**：`go test ./middleware ./bootstrap` 全绿；`key_by=user/ip+user` 下缺失 token、CSRF 403、413、权限 403 请求均计限流并返回 429（达阈值后）；同 UserID 不同 Tenant/Guard 不共享 bucket；Redis 故障时认证/保护路由按约定 fail-closed。
- **回归测试**：扩展现有 `TestBootstrapUserRateLimit...`，新增 CSRF/body-limit/perm 失败路径、多租户 key 隔离、后端错误注入测试。
- **状态**：已实现

### T54 生产安全校验基线（必须修复 · P1）

- **来源**：I-13、F-18、D-3（生产 Secure 未强制、trusted_proxies 过宽、`api_docs.enabled=true` 生产仅警告）
- **行为**：在 production 启动校验中强制 `session.secure=true`、`cookie.secure=true`；校验 `server.trusted_proxies` 拒绝全网/通配宽范围（明确报错）；按既有“local/dev only”定位拒绝 production 暴露 `api_docs` 或要求显式安全配置（不新增无关功能）；检查错误文案与文档一致。保留 local/dev 默认行为。
- **文件**：`bootstrap/bootstrap.go`、`bootstrap/bootstrap_test.go`、`bootstrap/apidocs.go`、`bootstrap/apidocs_test.go`、`docs/manual/bootstrap-config.md`、`docs/architecture/session.md`、`docs/manual/api-docs.md`、`docs/architecture/api-docs.md`、`docs/manual/configuration.md`
- **依赖**：T2、T8、T46
- **验收线**：`go test ./bootstrap` 全绿；production 下 `secure=false`、`trusted_proxies=["0.0.0.0/0"]`、`api_docs.enabled=true` 返回明确启动错误；local/dev 配置不回归；bootstrap 配置文档与代码一致。
- **回归测试**：新增 production 配置矩阵测试（session/cookie/proxy/api_docs），以及合法 production 配置通过测试。
- **状态**：已实现

### T55 JWT Refresh 重放检测与并发撤销（必须修复 · P1）

- **来源**：F-11（refresh 只消费不检测重用；RevokeAll 与 Sign 并发未串行化）
- **行为**：为 refresh token 增加 token family/重用检测，检测旧 token 重放时撤销该用户/该 guard 的全族 refresh；`RevokeAll`、`Sign`、`Refresh` 共用 per-user 串行化锁并正确释放；明确 access token 短 TTL/撤销窗口并在文档中固定，不新增管理后台等业务功能。
- **文件**：`auth/jwt.go`、`auth/auth_test.go`、`auth/regression_test.go`、`docs/architecture/auth.md`、`docs/manual/auth.md`
- **依赖**：T3、T5
- **验收线**：`go test ./auth -count=1` 全绿；旧 refresh 再次使用返回错误并撤销同族 token；并发 `Sign/Refresh/RevokeAll` 无竞态；错误 refresh/错 guard 不互相影响。
- **回归测试**：新增 refresh 重用/族撤销/并发撤销/失败不签发测试；现有 JWT/Refresh/Revoke/RBAC 测试通过。
- **状态**：已实现

### T56 Redis Streams 队列 inflight 与保留策略（必须修复 · P1）

- **来源**：F-12、P-1（批次未标记 inflight 被 XAUTOCLAIM 重复处理；stream 无 trim）
- **行为**：`XReadGroup` 取出的整批 entry 在处理前统一标记 inflight 并由 heartbeat 续期；`reclaimPending` 跳过本地 inflight；为 stream 增加可配置/有界保留（MaxLen 近似或等价的清理策略），避免长期无限增长；保持 handler panic 恢复、重试、DLQ 语义和现有 `WithDelay` 行为。
- **文件**：`queue/redis.go`、`queue/review_regression_test.go`、`config/queue.go`、`config/defaults.go`、`docs/manual/queue.md`、`docs/architecture/queue.md`、`docs/manual/configuration.md`、`scaffold/templates/config.toml.tmpl`
- **依赖**：T3、T13、T14
- **验收线**：`go test ./queue -run 'TestRedis|TestAck|TestRetryDLQ|TestDelay'` 全绿；慢 handler + `WithConcurrency>1` 下无重复并发执行；stream 长度按配置/策略受控；现有 poison/DLQ/retry 测试通过。
- **回归测试**：新增多 consumer 慢 handler/XAUTOCLAIM 复现（并发）、stream trim/XLEN 增长测试、consumer 实例名测试。
- **状态**：已实现

### T57 Database queue lease 续租与失权取消（必须修复 · P1）

- **来源**：F-13、P-2（续租忽略错误、无超时、不检查 RowsAffected、不取消 handler）
- **行为**：续租使用独立有 timeout 的 context；检查 DB error 与 `RowsAffected==0`，连续失败达到阈值时取消当前 job 的 handler context/标记 lost；lease 计算避免误用被取消的父 context；finish 保持 token 条件 ownership 校验；不改变队列公开接口。
- **文件**：`queue/database.go`、`queue/review_regression_test.go`、`docs/architecture/queue.md`、`docs/manual/queue.md`
- **依赖**：T3、T14
- **验收线**：`go test ./queue -run 'TestDatabase|TestDatabaseConcurrent'` 全绿；模拟续租失败/RowsAffected=0 时 handler 收到取消且不会继续写入；正常长任务续租仍保持 lease；现有并发/DLQ 测试通过。
- **回归测试**：新增续租 SQL 失败、被抢占、时钟偏移、context 取消测试。
- **状态**：已实现

### T58 RabbitMQ 连接/确认/延迟队列可靠性（必须修复 · P1）

- **来源**：F-14、P-4（无重连、无 publisher confirm、按毫秒创建无界 durable delay 队列）
- **行为**：RabbitMQ 驱动增加连接/channel 监控重建；启用 publisher confirm/mandatory 并传播发布失败；延迟队列使用有界/可回收策略（限制 TTL 类别、队列清理/上限），保持 `WithDelay` 语义；不新增新 broker 能力接口。
- **文件**：`queue/rabbitmq.go`、`queue/rabbitmq_test.go`、`docs/architecture/queue.md`、`docs/manual/queue.md`
- **依赖**：T14
- **验收线**：`go test ./queue` 全绿；无 broker 时仍走 mock fallback；有 broker 集成测试时连接关闭后能恢复消费/发布，publish 确认失败返回错误，延迟队列数量受控/空闲可回收。
- **回归测试**：使用可替换的 AMQP 接口/fake 或 CI RabbitMQ 容器测试：断线重连、confirm 失败、不同延迟 TTL、队列回收；无 broker 环境使用 build tag/集成测试跳过并明确报告。
- **状态**：已实现

### T59 Shutdown 期间 handler/WebSocket drain（必须修复 · P1）

- **来源**：F-15、P-3（Shutdown 超时后 `srv.Close` 立即释放共享资源；hijacked WS 不等待）
- **行为**：追踪活动 HTTP handler 与 hijacked WebSocket 连接；`shutdown_timeout` 到期后取消请求 context/关闭连接，并在有界等待后（或明确超时策略）才执行依赖资源 close hooks；`websocket.Manager.Close` 等待 connection pumps/Upgrade handler 退出；保证 Session post-handler Save 不在资源关闭后执行。
- **文件**：`bootstrap/serve.go`、`bootstrap/shutdown_test.go`（新增）、`router/router.go`、`router/regression_test.go`、`websocket/connection.go`、`websocket/manager.go`、`websocket/websocket_test.go`、`docs/architecture/core-architecture.md`、`docs/manual/bootstrap-config.md`、`docs/architecture/websocket.md`
- **依赖**：T8、T48
- **验收线**：`go test ./bootstrap ./websocket` 全绿；慢 handler 超过 `shutdown_timeout` 时 DB/Redis/cache close hooks 不在 handler 仍访问资源时执行；活动 WebSocket 连接在 SIGTERM 下有界退出，不再有资源关闭后写入；正常 shutdown 退出码 0。
- **回归测试**：新增慢 handler + shutdown timeout、活动 WebSocket + SIGTERM、连接关闭期间 handler 访问 DB/cache 的集成测试。
- **状态**：已实现

### T60 SMS 部分失败契约与 Notification dedup（必须修复 · P1）

- **来源**：F-16（腾讯/华为云发送部分号码失败仍返回 nil error；Notification 标记整通道成功）
- **行为**：统一 SMS 驱动的结果/错误契约：全部失败返回 error，部分失败返回包含 Fail 信息的 typed error/结果；Notification 仅在通道完全成功时写 dedup marker，部分失败按失败通道重试/记录；不新增短信供应商。
- **文件**：`sms/sms.go`、`sms/tencent.go`、`sms/huawei.go`、`sms/aliyun.go`、`sms/cloud_test.go`、`sms/review_regression_test.go`（新增）、`notification/notification.go`、`notification/notification_test.go`、`docs/manual/sms.md`、`docs/architecture/sms.md`、`docs/architecture/notification.md`
- **依赖**：T20、T21、T38
- **验收线**：`go test ./sms ./notification` 全绿；模拟厂商响应中部分收件人失败时，Send 返回可识别部分失败错误，Notification 不把该通道标记为全部成功且会进入重试；全成功保持原行为。
- **回归测试**：为腾讯/华为/阿里响应构造 fixture（全成功、全失败、部分失败），断言 SendResult 与 error；Notification 部分失败回调测试。
- **状态**：已实现

### T61 make policy 多词资源键一致性（必须修复 · P1）

- **来源**：I-10、F-17（模板注册 `user_profile`，`auth.policyFor` 查找 `userprofile`，Policy 静默回退 RBAC）
- **行为**：统一 `RegisterPolicy` 与 `policyFor` 的规范化契约；修改 `make policy` 模板使用与 `auth` 一致的 canonical 类型键；不改变资源授权语义；保留明确冲突/重复注册检查。
- **文件**：`scaffold/templates/make/policy.go.tmpl`、`scaffold/make.go`、`scaffold/make_test.go`、`auth/policy.go`、`auth/policy_test.go`、`docs/architecture/auth.md`、`docs/manual/auth.md`
- **依赖**：T9b、T36
- **验收线**：`go test ./scaffold ./auth` 全绿；`axon make policy UserProfile` 生成代码注册键能被 `auth.Can(..., &models.UserProfile{})` 命中；可注入 Authorizer 不会在策略存在时被静默 fallback；单字 `Post` 及重复注册测试通过。
- **回归测试**：新增多词资源 Policy 命中/拒绝测试；生成模板输出与 `policyFor` 规范化单元测试。
- **状态**：已实现

### T62 配置嵌套键大小写与 Section env 发现（建议修复 · P2）

- **来源**：I-11、F-20（Viper 递归小写化嵌套 map key；Section env 只遍历 defaults）
- **行为**：修复/规范化配置合并，保证 connection/disk/guard/动态 map key 的大小写语义有确定行为（保留或明确报错，不静默改写）；为 Section 空 map/动态键提供可发现的 env 覆盖规则，或明确文档限制并加校验；不合并/重写整个 Viper/Section 双引擎。
- **文件**：`config/config.go`、`config/section.go`、`config/section_loader.go`、`config/review_regression_test.go`、`config/section_test.go`、`docs/manual/configuration.md`、`docs/architecture/config-system.md`
- **依赖**：T2
- **验收线**：`go test ./config` 全绿；配置含大写 connection/disk/guard 名时按文档契约保留或返回明确错误，不静默小写化；Section 空 map env 行为有测试/文档。
- **回归测试**：新增大小写 map key、默认 key 与嵌套 key 查找、Section 空 map `AXON_*` 测试；保留 `${VAR}`/duration/未知 section 测试。
- **状态**：已实现

### T63 Cache 保留键空间、Clear 与后端值语义（建议修复 · P2）

- **来源**：F-23、P-7（`Clear` 可能删除锁键；组件前缀混杂；memory/ristretto 返回可变引用）
- **行为**：定义并保护锁/session 等保留键前缀，`Clear` 不删除锁和运行期安全键；统一关键 key 命名空间常量；对 memory/ristretto 的 `Get` 返回值提供一致副本或明确不可变契约测试；不改变 CacheInterface 的公开签名（接口错误返回改造留未来版本）。
- **文件**：`cache/cache.go`、`cache/redis.go`、`cache/memory.go`、`cache/ristretto.go`、`cache/database.go`、`cache/review_test.go`（新增）、`lock/lock.go`、`session/session.go`、`session/manager.go`、`auth/jwt.go`、`auth/authorizer.go`、`captcha/image.go`、`captcha/behavior.go`、`notification/notification.go`、`middleware/ratelimit.go`、`docs/manual/cache-redis-lock.md`、`docs/architecture/cache.md`
- **依赖**：T3、T25
- **验收线**：`go test ./cache ./lock ./session` 全绿；`Clear` 后持有的 lock/session 锁键仍存在且可释放；memory/ristretto 的 map/slice 修改不污染缓存值或按契约明确失败；键命名空间测试通过。
- **回归测试**：新增 Clear 保留前缀、lock key 保护、跨后端值拷贝语义、命名空间一致性测试。
- **状态**：已实现

### T64 WebSocket Origin、连接生命周期与 bus 边界（建议修复 · P2）

- **来源**：F-24、P-8（默认 Origin 接受所有来源；连接不感知 token 过期；硬编码 `"ws:bus"` 与无超时 Publish）
- **行为**：明确并加固 Origin 默认策略（空 allowlist 不默认接受所有来源，或要求显式配置）；对长连接增加 token 过期/撤销检查或连接寿命上限；Redis bus channel 按应用/配置隔离，Publish/Close 使用有界 context 并避免串行关闭长尾；不引入新协议。
- **文件**：`support/identity.go`、`auth/jwt.go`、`config/web.go`、`config/defaults.go`、`scaffold/templates/config.toml.tmpl`、`websocket/manager.go`、`websocket/connection.go`、`websocket/bus.go`、`websocket/websocket_test.go`、`websocket/review_regression_test.go`、`bootstrap/bootstrap.go`、`bootstrap/regression_test.go`、`docs/architecture/websocket.md`、`docs/manual/websocket.md`
- **依赖**：T7、T48
- **验收线**：`go test ./websocket ./bootstrap` 全绿；未配置 Origin 的默认行为有安全测试；过期/撤销 token 连接被关闭或不能继续发送；不同 Application 的 Redis bus 频道隔离；关闭有界且不阻塞。
- **回归测试**：新增恶意 Origin 握手测试、JWT 过期/撤销连接测试、双 Manager Redis bus 隔离测试、Publish 超时/关闭耗时测试。
- **状态**：已实现

### T65 CLI 最小启动边界（建议修复 · P1 子项）

- **来源**：I-12、F-04（`migrate`/`seed`/`routes:list` 走完整 Bootstrap，强制 Redis/JWT/i18n 等）
- **行为**：为 `migrate`/`seed`/`routes:list` 引入最小 boot profile，只构造命令所需依赖（至少数据库/配置/日志；不启动 Redis/WS/cron/notification 等无关组件）；`serve` 保持完整启动；不把驱动拆分子包的大重构纳入本任务。
- **文件**：`bootstrap/bootstrap.go`、`bootstrap/run.go`、`bootstrap/run_test.go`、`docs/manual/cli-scaffold.md`、`docs/manual/getting-started.md`
- **依赖**：T8、T48
- **验收线**：`go test ./bootstrap -run 'TestMigrate|TestSeed|TestNewRootCommand'` 全绿；关闭 Redis 时 `migrate`/`seed` 仍可通过（在 SQLite/DB 可用时）；`serve` 仍要求完整依赖；`routes:list` 不依赖 Redis 生效。若因对外行为限制暂不实现，必须将本条保留为“建议修复”并在文档明确当前限制。
- **回归测试**：新增关闭 Redis/miniredis 不可用情况下 `migrate`/`seed`/`routes:list` 测试，以及 `serve` 仍失败测试。
- **状态**：已实现

### T66 文档、任务索引与测试示例同步（建议修复 · P2）

- **来源**：D-4、D-6、F-30（`docs/manual/testing.md` 示例缺 import；T1–T43 与新能力脱节；manual 数量/测试依赖描述漂移）
- **行为**：更新 `docs/manual/testing.md` 可编译示例（补 import、移除不实依赖声明）；在 `docs/project/tasks.md` 合并本整改阶段并保持 T 编号/T 状态同步；更新 `docs/README.md`、`docs/manual/README.md` 数量与索引；修正 session/bootstrap-config 等文档与最终校验一致；本任务不修改业务代码。
- **文件**：`docs/manual/testing.md`、`docs/architecture/testing.md`、`docs/architecture/framework-overview.md`、`docs/project/tasks.md`、`docs/README.md`、`docs/manual/README.md`、`docs/architecture/session.md`、`docs/manual/session.md`、`docs/manual/bootstrap-config.md`、`testutil/doc_examples_test.go`（新增）
- **依赖**：T45、T61（其他任务的文档更新随各任务入库；本任务做统一收尾）
- **验收线**：`docs/manual/testing.md` 示例可编译（或通过文档代码检查）；`docs/README.md` 索引链接可达；`tasks.md` 与当前实现/状态无未登记能力；`go test ./...` 不受文档变更影响。
- **回归测试**：文档代码块编译检查脚本/CI；链接检查；必要时为 testing 示例增加 testutil 编译测试。
- **状态**：已实现

### T67 Scaffold 生成事务与升级元数据（建议修复 · P2）

- **来源**：F-29、P-5（`Generate` 部分写入留下非空半成品目录；未提供版本元数据/升级基础）
- **行为**：`Generate` 先写临时目录，全部渲染成功后再 rename/原子落位，失败清理；生成项目写入框架/模板版本元数据（供未来 `axon upgrade` 使用），不新增升级命令本身（升级 CLI 留未来版本）。保持目录非空拒绝与 `.env` 0600 语义。
- **文件**：`scaffold/scaffold.go`、`scaffold/scaffold_test.go`、`docs/architecture/scaffold.md`、`docs/manual/cli-scaffold.md`、`docs/project/tasks.md`、`docs/README.md`
- **依赖**：T9、T45
- **验收线**：`go test ./scaffold` 全绿；模拟模板/写入失败后目标目录不存在或为空且无临时残留；成功生成保留所有预期文件与权限；版本元数据可读。
- **回归测试**：注入渲染/写入错误的失败测试、临时目录清理测试、生成成功文件/权限/版本元数据测试。
- **状态**：已实现

### T68 Provider 覆盖契约守卫与 SetCache 去重保护（建议修复 · P2）

- **来源**：F-05、P-6、D-5（运行期 setter 无 phase 约束；`SetCache` 覆盖显式 notifier dedup；`SetCipher/SetLogger/SetDatabase/SetRedis` 可能 split-brain）
- **行为**：引入 bootstrap/serve 阶段标记，Provider 完成后禁止/拒绝运行期替换核心依赖（不改变 `Application` 公开字段的具体类型）；`SetCache` 只在未显式配置 dedup 时应用默认 cache，不覆盖 Provider 的 `SetDedupStore`；对无法安全传播的 `SetDatabase/SetRedis/SetCipher/SetLogger` 明确错误/文档约束，避免静默 split-brain；不进行全量依赖注入/不可变 Application 重构（留未来版本）。
- **文件**：`app.go`、`app_auth.go`、`app_cache.go`、`app_captcha.go`、`app_cookie.go`、`app_cron.go`、`app_crypt.go`、`app_db.go`、`app_event.go`、`app_filesystem.go`、`app_httpclient.go`、`app_i18n.go`、`app_mail.go`、`app_notification.go`、`app_queue.go`、`app_redis.go`、`app_session.go`、`app_sms.go`、`app_validate.go`、`app_view.go`、`app_websocket.go`、`notification/notification.go`、`bootstrap/bootstrap.go`、`bootstrap/serve.go`、`bootstrap/followup_test.go`、`bootstrap/regression_test.go`、`docs/architecture/core-architecture.md`、`docs/manual/project-structure.md`、`docs/manual/bootstrap-config.md`、`docs/README.md`
- **依赖**：T48、T49
- **验收线**：`go test ./bootstrap ./...` 全绿；Provider 显式设置 notifier dedup 后调用 `SetCache` 不被覆盖；serving 开始后调用禁止的 setter 返回/记录明确错误且不静默改变运行依赖；所有已有 Provider 覆盖测试保持通过。
- **回归测试**：Provider 阶段 setter 允许、serve 后拒绝、SetCache 保留 dedup、SetDatabase/SetRedis 覆盖边界测试；并发 serve + setter 的 `-race` 测试（验证错误路径而非竞态）。
- **状态**：已实现

---

## 暂不纳入本轮修改的清单

### 暂时不需要修改

| 问题 | 来源与位置 | 暂缓原因 | 后续验证方法 |
|---|---|---|---|
| `database.FromRoute` 让数据层导入 gin/http | `database/bind.go:1-36`（F-32） | 当前设计已明确且文档注明；非本轮阻塞，移动到 `router/http` 适配层需要额外包边界调整 | 后续若支持非 Gin 复用，增加无 gin 依赖的编译/接口测试 |
| Event WorkerPool 默认 eager 100 goroutine、队列桥接 envelope 丢失 Message.ID、Notification 构造参数为具体 `*websocket.Manager` | `event/workerpool.go:28-38`、`event/queue_bridge.go`、`notification/notification.go:41-73`（F-31） | 当前无已证实的核心功能故障；属于长期 API/资源形态优化 | 后续用 `goleak`/事件 ID 透传契约测试专项评估 |
| `Raw()` 健康探针存在的必要性 | `bootstrap/bootstrap.go:759-776`、`router/route.go:108-111` | 健康检查绕过 session/CSRF/限流是有意设计，已在 T50 限制 Raw 与安全元数据的危险组合 | 保留 `/healthz`、`/readyz` 现有契约测试 |

### 需要未来版本再考虑

| 问题 | 来源与位置 | 暂缓原因 | 未来任务/验证方法 |
|---|---|---|---|
| 拆分全部云驱动为子包、按需/惰性启动完整能力栈 | `app.go:8-28`、`bootstrap/bootstrap.go:412-686`、`go.mod`（F-04） | 涉及公共模块布局、Options 和构建产物，属于大范围架构重构；本轮仅由 T45 解决生成项目可构建、T65 缩小 CLI 启动范围 | 未来任务 `F-04`：建立驱动注册表/子包边界；验收最小 API 应用无需 Redis/JWT/locale 可启动，依赖图/二进制体积下降 |
| Application 运行期依赖完全不可变、移除所有 setter、统一依赖注入 | `app.go:31-37,84-108`、`app_*.go`（F-05/D-5） | 会破坏现有 Provider/测试公开契约，需单独版本设计；T68 先做阶段守卫与去重保护 | 未来任务 `F-05`：`Options` 构造期注入全部核心依赖；`Set*` 移除/弃用；验收并发两个 Application 无全局串扰 |
| 其余全局注册表/服务（`database.SetEnv/SetIDStrategy/SetNodeID`、tracing、factory/seeder/policy 全局等）完全实例化 | `database/model.go:18-42`、`database/env.go:7-15`、`tracing/tracing.go`、`auth/policy.go`、`factory/factory.go`、`seed/seeder.go`（F-03） | 需要 GORM 回调与多个包 API 的长期迁移；T46/T47/T48/T49 先覆盖启动回滚、logger 并发和 lifecycle/cipher | 未来任务 `F-03b`：按能力引入 per-Application injection；验收多实例并发启动和关闭无串扰 |
| Viper `Config` 与 `Section[T]` 两套加载/优先级/校验管线合并 | `config/config.go`、`config/section_loader.go`、`config/section.go`（F-20） | 当前功能可用；合并会改变配置扩展/兼容契约；T62 只修复大小写/env 可发现性 | 未来 `F-20`：单一配置加载器/快照；验收所有既有配置优先级与错误路径回归 |
| Session/Cron/Lock 分布式锁 TTL 续期、Stop 重入与失权回调重构 | `cron/scheduler.go:262-288`、`session/manager.go:300-323`、`lock/lock.go:100-200`（F-22） | 需要统一 lock/lease API，影响多个并发组件；当前先通过 T48/T57/T59 修生命周期和队列边界 | 未来 `F-22`：增加 lease heartbeat/lost context 契约；验收慢临界区、并发 Stop、多实例租约测试 |
| Cache 接口区分 unavailable 与 miss、返回副本的统一接口改造 | `cache/redis.go:57-101`、`cache/cache.go`（F-23） | 会改变公共 `CacheInterface` 签名，属于 API 演进；T63 先处理保留键空间/清理/值语义 | 未来 `F-23`：错误类型/上下文超时；验收 Redis 故障不误判 miss，跨后端副本语义一致 |
| HTTPClient SSRF allowlist、重定向策略、响应体硬上限 | `httpclient/client.go`（F-25） | 需要新增安全配置/API，超出本轮既有缺陷修复范围；当前先通过文档警示 | 未来 `F-25`：SafeURL/私网/元数据拒绝与响应上限；验收恶意 URL/重定向/超大响应测试 |
| RBAC Authorizer `Check` 向 context/error 返回迁移、version bump 管理 API | `auth/authorizer.go:13-58`、`auth/policy.go`（F-26） | 公开接口变更影响 middleware/用户自定义实现；当前 T55/T61 先修 JWT/策略键 | 未来 `F-26`：`Check(ctx,...) (bool,error)` 或 context-aware 变体；验收 provider 超时/故障 fail-closed，全量失效测试 |
| Filesystem local Put size/ACL/原子写、symlink TOCTOU、S3 presign TTL 统一校验 | `filesystem/local.go:40-160`、`filesystem/s3.go`、`filesystem/helpers.go`（F-27） | T44 先解决 P0 根目录隔离；其余涉及驱动接口/安全策略，单独任务避免扩散 | 未来 `F-27`：统一 `validateTTL`、size/atomic/ACL 契约；验收保留路径、超大上传、symlink race、presign 过期测试 |
| Crypt keyring/多代密钥 id、cookie HMAC previous key 兼容、批量重加密工具 | `crypt/cipher.go`、`crypt/encrypted.go`、`cookie/cookie.go`（F-28） | 属于密钥管理能力演进和 CLI 新功能，非本轮缺陷修复 | 未来 `F-28`：key id/ciphertext metadata/轮换 reencrypt 命令；验收多代轮换/旧 cookie 兼容/重加密 |
| NSQ 多 nsqd 故障转移、RocketMQ 真实 broker Probe/批量确认语义 | `queue/nsq.go`、`queue/rocketmq.go`（F-14 剩余部分） | T58 先修 RabbitMQ；NSQ/RocketMQ 需要真实 broker 契约和后续接口变化 | 未来 `F-14b`：RabbitMQ/NSQ/RocketMQ 统一连接健康/重连 contract test，验收断线/节点故障/批量重试 |

---

## 整改阶段收尾验收（替换原收尾验收）

```bash
# 1. 框架库全量检查
go build ./... && go vet ./... && go test ./... && go test -race ./...

# 2. 生成项目独立构建与运行（按 T45 确定的版本/replace 策略）
#    temp=$(mktemp -d); axon new example.com/verify; cd "$temp/verify"
#    go mod tidy && go build ./... && go test ./...
#    go run . migrate && go run . seed
#    启动 serve（独立端口）验证 /healthz /api/ping /openapi.json，SIGTERM 退出 0

# 3. 整改专项回归
go test ./bootstrap ./router ./session ./middleware ./config ./queue ./auth ./sms ./notification ./websocket ./cache ./scaffold -count=1
go test -race ./logger ./bootstrap ./router ./session ./middleware ./queue ./auth ./notification ./websocket -count=1

# 4. 多实例集成测试（CI 专用，Redis/DB/broker 可用时执行；不可用时必须跳过并记录原因）
#    2+ 进程：Redis Streams 重复/stream 长度、DB queue lease、cron/session 共享 Redis、WS bus、SIGTERM drain
```

覆盖验收结论必须记录：`go build`、`go vet`、`go test`、`go test -race`、生成项目独立 `go mod tidy/build/test/serve`、多实例集成测试（或明确环境不可用及跳过的测试列表）。任何一项失败都不得标记阶段完成。
