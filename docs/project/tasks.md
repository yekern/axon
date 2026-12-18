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

## 阶段 5 · 两轮架构审查整改与二次审核补齐（T44–T74）

> 整改纪律：不新增业务能力；每个任务一个提交；只修改任务「文件」清单；先补回归测试再改实现；必须修复项完成后再进入建议修复项。严禁把多个无关模块合入同一任务。
>
> 任务标记：`必须修复`（P0/P1 正确性、安全、数据或阻塞性缺陷）；`建议修复`（P2/P3 可维护性、边界和文档）；`暂时不需要修改` / `需要未来版本再考虑` 见阶段末清单。
>
> 当前进度:T44-T95 已完成;阶段 7 后续治理任务全部完成。阶段 8 后续治理规划 T96-T100 全部完成;阶段 9 Bootstrap 拆分 T101-T107 全部完成;阶段 10 全仓包边界治理 T108-T122 全部完成;阶段 11 两轮审查整改 T123-T138 全部完成。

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
| T69 Lock/Cron/Session 租约失权与并发 Stop 最小修复 | 必须修复 · P1 | T18、T25、T37、T48、T57、T59 | F-22 |
| T70 Cache unavailable/miss 区分与安全路径 fail-closed 最小修复 | 必须修复 · P1 | T3、T25、T55、T63、T69 | F-23 |
| T71 Filesystem 本地路径竞争/原子写与 S3 TTL 最小修复 | 必须修复 · P1 | T10、T11、T44 | F-27 |
| T72 HTTPClient 响应硬上限与 SSRF 信任边界最小修复 | 必须修复 · P1 | T31 | F-25 |
| T73 进程全局状态所有权/回滚与多 Application 限制 | 必须修复 · P1 | T46、T47、T48、T49 | F-03b |
| T74 NSQ/RocketMQ 未验证边界与生产配置校验 | 建议修复 · P2 | T13、T14、T58 | F-14b |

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

### T69 Lock/Cron/Session 租约失权与并发 Stop 最小修复（必须修复 · P1）

- **来源**：F-22（cron 并发 Stop 提前释放租约、Start-during-Stop 泄漏旧租约、续租错误无限忽略；`lock.Do` 失权不取消临界区；session 分布式锁固定 TTL 无续租）
- **行为**：不引入统一 fencing/lease 大重构，只修当前正确性边界：cron 用明确的 stopping/draining 状态共享同一次 Stop 等待，禁止第二个 Stop 在在途任务结束前 `closeLeases`，Start 与 Stop 的代数/旧租约交接串行化，续租/释放使用有界 context，续租失败达到租约 TTL 时标记 lost、取消 job context 并停止错误释放；明确 job 内同步 Stop 的处理（安全支持或明确拒绝/文档限制）。`lock` 续租/释放加有界 context、跟踪 lost，并新增 additive context-aware `DoContext(ctx, fn func(context.Context) error)`（保留现有 `Do` 签名；失权/超时取消传入 fn 的 context 并返回 `ErrLost`；`Do` 的短临界区限制写入文档）。session 分布式锁使用有界 TTL/心跳并对齐等待与 TTL，续锁失权或解锁错误向上返回，不能静默继续 Save。统一 lease 公共 API/fencing 语义留未来 F-22。
- **文件**：`lock/lock.go`、`lock/lock_test.go`、`lock/regression_test.go`、`cron/scheduler.go`、`cron/scheduler_test.go`、`cron/review_scheduler_test.go`、`session/manager.go`、`session/session_test.go`、`docs/architecture/lock.md`、`docs/architecture/cron.md`、`docs/manual/cache-redis-lock.md`、`docs/manual/cron.md`
- **依赖**：T18、T25、T37、T48、T57、T59
- **验收线**：`go test ./lock ./cron ./session -count=1` 与 `go test -race ./lock ./cron ./session -count=1` 全绿；并发两个 Stop 时 job 结束前租约不被释放、Stop 等待语义一致；Stop 期间 Start 不留下旧续租 goroutine；续租错误达到 TTL 后 job context 被取消且不会重复执行租约；`DoContext` 失权立即取消 critical section 并返回 `ErrLost`；session 锁获取超时、续锁失败和解锁错误均可观察、不无界阻塞；self-Stop 的约定有测试/文档且不静默死锁。
- **回归测试**：注入失败/阻塞 `AtomicLockStore` 的续租错误、慢临界区、并发 Stop、Start-during-drain、job 超时/ctx 取消、`lock.DoContext` 失权取消、session 慢 store 锁 TTL/等待对齐、解锁 CompareAndDelete 错误；保留现有 cron/lock/session 套件。
- **状态**：已实现

### T70 Cache unavailable/miss 区分与安全路径 fail-closed 最小修复（必须修复 · P1）

- **来源**：F-23（Redis/database cache 读错误被当作 miss，导致 session 误建/误失效并提前发 cookie、JWT refresh 误判重放撤销家族；`CacheInterface` 签名变更仍延期）
- **行为**：不改变 `CacheInterface` 公开签名；在 `cache` 增加可选错误感知读取能力（内置 memory/ristretto/redis/database 后端实现，能区分 miss、后端错误与损坏 payload；损坏 payload 仍按现有删除/miss 策略，后端故障返回 error）。session 的 load/From/Save/SyncCookie 改用错误感知路径：后端读错误不得伪造新匿名 session、不得丢弃 pending delta 或误标 invalid；middleware 在存储不可用时 fail-closed（拒绝请求或明确 503，不进入业务 handler）且在新 cookie 成功持久化前不写 `Set-Cookie`；Save/锁错误向上传播。JWT Refresh 遇到 cache 后端错误返回不可用，不触发 reuse-family 撤销；真正 miss 仍触发重放检测；`RevokeAll`/`InvalidateUser` 错误继续上抛。permission cache 读错误回退 provider（provider error 仍 deny）、limit/captcha/lock 安全策略复核 fail-closed；全量错误返回接口改造留未来 F-23。
- **文件**：`cache/cache.go`、`cache/redis.go`、`cache/database.go`、`cache/memory.go`、`cache/ristretto.go`、`cache/review_test.go`、`session/manager.go`、`session/session.go`、`session/session_test.go`、`middleware/session.go`、`middleware/session_test.go`、`auth/jwt.go`、`auth/regression_test.go`、`docs/architecture/cache.md`、`docs/architecture/session.md`、`docs/manual/session.md`
- **依赖**：T3、T25、T55、T63、T69
- **验收线**：`go test ./cache ./session ./middleware ./auth ./lock -count=1` 与 `go test -race ./cache ./session ./middleware ./auth ./lock -count=1` 全绿；错误注入下 `Get/GetAndDelete/Has` 可区分 unavailable 与 miss；关闭 Redis/DB cache 时已有 session cookie 的请求不被当作新 session、不产生未持久化 cookie、不执行 handler；Save 重读故障返回错误；JWT refresh 后端超时/断开不调用 family 撤销，真实缺失 key 仍撤销；正常 miss 行为回归不变。
- **回归测试**：失败 cache wrapper 的 Get/GetAndDelete/Has；Redis 关闭与 database cache 表关闭；已有 session 读/保存失败及 cookie header 断言；JWT cache 故障 vs 真实重放；permission provider 错误 deny 与 cache 故障 fallback；保留现有 session/auth/cache 套件。
- **状态**：已实现

### T71 Filesystem 本地路径竞争/原子写与 S3 TTL 最小修复（必须修复 · P1）

- **来源**：F-27（local resolve→open TOCTOU、Put 非原子且忽略 size/ACL/context、Delete/Move/Copy 越权风险；S3 presign 未调用 validateTTL；T44 仅覆盖静态根目录隔离）
- **行为**：local 所有读写/删除/复制/移动改用 root-safe 文件操作（Go 1.27 `os.Root` 或等价 openat/不跟随 symlink 的实现），拒绝 symlink 逃逸及解析后替换的 TOCTOU，Delete/Move/Copy 不触碰根目录外目标；保留并验证合法 symlink 根目录行为。Put/Copy 使用同目录临时文件 + 原子 rename，失败/取消保留旧对象并清理临时文件；校验已知 size（负数拒绝、实际写入字节不等于声明 size 返回错误）、响应 context 取消；ACL/content-type 不再静默忽略（不支持的 ACL 明确报错或实现明确私有权限语义，文档写清）。S3 `SignedURL`/`UploadURL` 调用 `validateTTL` 并返回一致的非法 TTL 错误，修复仅覆盖 local 的伪 presign TTL 测试。不改变驱动接口，multipart/云加密留未来。
- **文件**：`filesystem/local.go`、`filesystem/s3.go`、`filesystem/helpers.go`、`filesystem/storage_test.go`、`filesystem/regression_test.go`、`filesystem/cloud_test.go`、`docs/manual/storage.md`、`docs/architecture/storage.md`
- **依赖**：T10、T11、T44
- **验收线**：`go test ./filesystem -count=1` 与 `go test -race ./filesystem -count=1` 全绿；symlink 逃逸/解析后替换/删除根外路径均被拒绝；Put/Copy 失败或取消时旧对象保留、无临时残留、size 不匹配报错；ACL 不支持场景明确失败而非静默；S3 presign TTL 非正/超长在 SDK 调用前报错；现有根目录隔离测试保持通过。
- **回归测试**：本地 symlink 逃逸与替换竞态、Delete/Move/Copy 边界、失败/取消原子写与旧对象保护、size 校验、ACL 契约、context 取消、S3 presign TTL 离线测试、既有 storage/cloud 套件。
- **状态**：已实现

### T72 HTTPClient 响应硬上限与 SSRF 信任边界最小修复（必须修复 · P1）

- **来源**：F-25（无 URL/IP 校验、默认跟随跨主机/降级重定向、DNS rebinding、无响应体上限；文档未明确警告）
- **行为**：新增 `http_client.max_response_bytes`（默认有限值，如 10 MiB，<=0 校验拒绝），通过 resty `SetResponseBodyLimit` 对普通响应与错误响应统一生效；超限返回明确错误、不得把完整 body 读入内存或重试；保留现有超时/重试/URL 脱敏/context 行为。SSRF 完整 SafeURL/allowlist/重定向/DNS 钉扎留在未来 F-25；当前版本必须在 `docs/manual/httpclient.md`、`docs/architecture/httpclient.md` 与生成项目 `examples/storage_http.go` 标注**HTTPClient 仅用于服务端可信目标，禁止直接请求用户提供的 URL**，否则应用层必须自行做 scheme/host/IP/重定向/DNS 校验；不得再把 HTTPClient 宣称为不可信 URL 安全客户端。
- **文件**：`httpclient/client.go`、`httpclient/client_test.go`、`config/http.go`、`config/defaults.go`、`docs/manual/httpclient.md`、`docs/architecture/httpclient.md`、`scaffold/templates/examples/storage_http.go.tmpl`
- **依赖**：T31
- **验收线**：`go test ./httpclient ./config ./scaffold -count=1` 与 `go test -race ./httpclient -count=1` 全绿；2xx/4xx/5xx 超大响应在限制处中止且不重试，错误包含明确上限信息；配置默认值/覆盖/非法值校验通过；文档与生成示例均有可信 URL 边界警告，现有 client/retry/timeout/redaction 测试保持通过。
- **回归测试**：httptest 超大成功/错误 body、请求次数断言、自定义 max bytes、配置默认与非法值、既有 URL 脱敏/重试/超时测试、生成项目示例注释检查。
- **状态**：已实现

### T73 进程全局状态所有权/回滚与多 Application 限制（必须修复 · P1）

- **来源**：F-03b/F-46/F-47/F-49（`activeApp` 单槽、`database.SetEnv/SetIDStrategy/SetNodeID`、tracing/logger 全局、policy/factory/seeder 全局注册表、`time.Local`/Gin、`config.Load` `.env` 写进程环境；失败回滚与多 Application 串扰）
- **行为**：不进行全量 per-Application DI；先做当前版本最小归属/回滚修复：`bootstrap` 对全局快照 apply/restore 增加所有权/代数校验与序列化，失败启动不得回滚覆盖新 Application 状态，`activeApp` 正确恢复/拒绝已关闭目标；`tracing.Init(disabled)` 不得禁用既有 provider，初始化失败/关闭必须 owner-checked 恢复；`logger` 恢复与延迟文件关闭具备所有权、失败回滚不恢复已关闭 sink；`database` 雪花节点切换保留各节点最后 ID，避免切回旧节点重复 ID，并恢复 env/strategy/node 所有权；`config.Load` 的 `.env` 读入不污染后续 Application/子进程（或记录归属并在结束时精确恢复）。文档明确当前运行时契约：一个进程只支持一个运行时 Application；多 Application 仅限顺序、无冲突内核配置的生命周期/测试场景，policy/factory/seeder/crypt 默认全局仍需未来 F-03b 实例化，禁止并发异构启动与依赖全局注册表隔离。全量 per-App 注入留未来 F-03b。
- **文件**：`bootstrap/bootstrap.go`、`logger/logger.go`、`tracing/tracing.go`、`database/model.go`、`config/config.go`、`bootstrap/bootstrap_test.go`、`bootstrap/regression_test.go`、`logger/logger_test.go`、`tracing/tracing_test.go`、`config/config_test.go`、`database/model_test.go`（新增）、`docs/manual/bootstrap-config.md`、`docs/architecture/core-architecture.md`
- **依赖**：T46、T47、T48、T49
- **验收线**：`go test ./bootstrap ./tracing ./logger ./database ./config -count=1` 与 `go test -race ./bootstrap ./logger ./tracing ./config -count=1` 全绿；`tracing.Init(enabled=false)` 保留已有 provider，失败启动不破坏旧 provider/logger；并发/重叠启动按所有权明确串行化或返回错误，失败回滚不覆盖新 app；雪花节点 A→B→A 不产生重复 ID；`.env` 不泄漏到其它 Application 环境；关闭 active app 不使包级 shim 命中已关闭 app；现有 life cycle/hook 测试及文档限制通过。
- **回归测试**：连续/并发 bootstrap 与失败回滚、tracing 禁用/失败归属、logger 延迟关闭与恢复、雪花节点切换 ID 单调性、`.env` 隔离、`activeApp` 关闭后路由/探针、文档契约断言；不执行全量依赖注入重构。
- **状态**：已实现

### T74 NSQ/RocketMQ 未验证边界与生产配置校验（建议修复 · P2）

- **来源**：F-14b（NSQ/RocketMQ 未做真实 broker 验证、RocketMQ 无 Prober 使 queue readyz 静默通过、NSQ producer 单点、`CheckProduction` 仅检查 endpoint 未校验凭据配对）
- **行为**：真实 broker 集成与连接重连/批处理语义继续留未来 F-14b；当前版本先消除误导性生产假设：`queue.CheckProduction` 校验 RocketMQ `Endpoint` 与 AccessKey/SecretKey 配对（半配置明确报错；NSQ 要求有效 nsqd 列表），bootstrap 在 production 使用 nsq/rocketmq 时记录明确“未通过真实 broker 验证/实验性”警告；RocketMQ 补齐可验证的 Probe 契约（若 SDK 无法提供健康检查则明确返回未验证错误，`/readyz` 不静默健康；NSQ Probe 仅覆盖 producer 的边界写入文档）；文档/架构/生成配置注释将 NSQ/RocketMQ 标记为实验性/需业务独立集成验收，并明确批确认、单 nsqd 故障转移未验证。
- **文件**：`queue/drivers.go`、`queue/nsq.go`、`queue/rocketmq.go`、`queue/cloud_test.go`、`bootstrap/bootstrap.go`、`bootstrap/bootstrap_test.go`、`docs/manual/queue.md`、`docs/architecture/queue.md`、`scaffold/templates/config.toml.tmpl`
- **依赖**：T13、T14、T58
- **验收线**：`go test ./queue ./bootstrap -count=1` 全绿；RocketMQ endpoint 缺失/凭据半配置在 production 启动失败；NSQ 空 nsqd 失败；RocketMQ queue 探针不再被误报健康（按实现返回真实错误或明确未验证错误）；production nsq/rocketmq 警告可断言；文档与生成配置明确未验证边界；不声称真实 broker 往返通过。
- **回归测试**：`CheckProduction` 各驱动/凭据配对测试、bootstrap readyz queue 探针测试、production 警告日志测试、文档/模板静态检查；不新增真实 broker 依赖。
- **状态**：已实现

---

## 阶段 6 · 后续演进规划（T75–T87，按优先级）

> 规划原则：先处理外部安全边界与验收门禁，再收敛运行时正确性/API，最后做架构演进与清理；每片独立提交、先补回归测试、只改任务文件清单，不把多个无关模块合入一片。以下「候选文件」在实施前可按代码现状微调，但不得扩大成无边界重构。

### 优先级总览

| 任务 | 等级 | 来源 | 主题 | 依赖 |
|---|---|---|---|---|
| T75 HTTPClient SafeURL/SSRF 策略 | **P0 安全** | F-25 | 拒绝私网/回环/元数据/重定向降级/DNS rebinding | T31、T72 |
| T76 收尾验收自动化门禁 | **P0 门禁** | 收尾验收 | 生成项目独立构建运行 + 多实例 CI 集成脚本 | T45、T65、T74 |
| T77 Authorizer CheckContext 与错误语义 | **P1** | F-26 | 请求 context/timeout、403 vs 503、版本失效 API | T5、T70 |
| T78 Cache 错误感知接口正式化 | **P1** | F-23 | 公共 Error/Context 读取接口与消费者迁移 | T3、T63、T70 |
| T79 统一 Lease/Fencing 原语 | **P1** | F-22 | heartbeat/lost context/fencing token 公共契约 | T37、T69 |
| T80 Per-Application 依赖实例化与 setter 收敛 | **P1** | F-03b/F-05 | 移除全局注册表/服务串扰，构造期 Options 注入 | T46–T49、T68、T73 |
| T81 真实 Broker 集成测试套件 | **P1/P2** | F-14b | NSQ/RocketMQ/RabbitMQ 真实连接/重连/故障语义 | T13、T14、T58、T74 |
| T82 多代密钥环与重加密工具 | **P2** | F-28 | keyring/ciphertext key id/cookie previous key/reencrypt CLI | T16、T40 |
| T83 驱动拆包与完整能力栈按需装配 | **P2** | F-04 | 可选驱动子包、API-only 应用最小依赖启动 | T8、T65 |
| T84 配置加载管线统一 | **P2** | F-20 | Viper Config 与 Section[T] 单管线/快照 | T2、T62 |
| T85 云存储上传/校验/加密语义 | **P2/P3** | F-27 余项 | multipart/checksum/content-type/流式/加密统一 | T10、T11、T71 |
| T86 Event/Notification 资源与构建形态清理 | **P3** | F-31 | lazy worker pool、Message.ID 透传、接口解耦 | T15、T38 |
| T87 数据绑定与 router 解耦 | **P3** | F-32 | `database.FromRoute` 移至适配层 | T34 |

### T75 HTTPClient SafeURL/SSRF 策略（P0）

- **来源**：F-25（T72 已做响应硬上限与可信 URL 警示，仍未阻止 SSRF）
- **行为**：为 `httpclient` 增加默认/可配置 SafeURL 策略：scheme allowlist；host allowlist；解析后 IP 阻断 loopback/private/link-local/multicast/unspecified/云元数据地址及 IPv4-mapped IPv6；dial-time 复核与 DNS 钉扎防 rebinding；`CheckRedirect` 逐跳重校验、限制跳数、禁止 HTTPS→HTTP 降级、跨域剥离敏感头；策略同时覆盖便捷方法与 `R(ctx)` 逃逸口；保留现有超时/重试/脱敏/响应体硬上限行为。
- **候选文件**：`httpclient/{client.go,safeurl.go,client_test.go,regression_test.go,safeurl_internal_test.go}`、`config/{http.go,defaults.go,config.go}`、`bootstrap/bootstrap.go`、`docs/manual/httpclient.md`、`docs/architecture/httpclient.md`、`scaffold/templates/{config.toml.tmpl,examples/storage_http.go.tmpl}`
- **依赖**：T31、T72
- **验收线**：`go test ./httpclient ./config ./bootstrap ./scaffold -count=1` 与 `go test -race ./httpclient ./config -count=1` 全绿；恶意 URL、私网/回环/元数据、重定向降级、跨域凭据、DNS rebinding 测试全部拒绝；可信白名单目标正常；既有重试/超时/脱敏/body limit 测试不回归；文档与生成配置/示例明确 SafeURL 默认与配置项。
- **回归测试**：恶意 scheme/host/IP、DNS 解析后替换（rebinding）、跨主机/降级重定向、敏感 header 跨域剥离、`R(ctx)` 覆盖、配置默认/覆盖/非法值；**状态**：已实现

### T76 收尾验收自动化门禁（P0）

- **来源**：整改阶段收尾验收（生成项目独立验证与多实例集成测试尚无统一自动化入口）
- **行为**：新增可重复执行的验收脚本/测试入口，自动完成：`axon new` 生成项目 → `go mod tidy` → `go build ./...` → `go test ./...` → `migrate`/`seed` → 启动 `serve` 验证 `/healthz`/`/api/ping`/`openapi.json` → SIGTERM 退出码 0；提供多实例集成测试入口（Redis Streams 重复/限长、database queue lease、cron/session 共享 Redis、WS bus、SIGTERM drain），外部服务/真实 broker 不可用时明确 skip 并输出原因，不伪造通过结果。
- **候选文件**：新增验收脚本/CI 配置（`scripts/verify-release.sh`、`scripts/verifyhelper/main.go`）、`scaffold/integration_test.go`、`integration/multi_instance_test.go`、`docs/README.md`、`docs/project/tasks.md`
- **依赖**：T45、T65、T74
- **验收线**：本地无外部 broker 时脚本仍能完成生成项目独立构建运行验证并对多实例测试给出明确 skip 列表；有 Redis/DB 环境时多实例测试通过；脚本失败即非零退出；不在框架运行时代码引入新功能。
- **回归测试**：生成项目独立构建/启动/退出冒烟；多实例 Redis Streams、database queue、cron/session/WS bus、SIGTERM drain；脚本幂等/清理临时目录；**状态**：已实现

### T77 Authorizer CheckContext 与错误语义（P1）

- **来源**：F-26（`Check` 无请求 context/超时，provider 错误与权限不足统一 403）
- **行为**：additive 增加 context-aware 权限检查接口/方法（如 `CheckContext(ctx, id, required) (bool, error)`），保留旧 `Check` 兼容包装；middleware 传入请求 context 并区分权限不足（403）与 provider/cache 不可用/超时（503）；provider 调用有可配置/可取消超时边界；补充权限缓存全量失效/version bump API；保持 `provider error/panic` fail-closed。
- **候选文件**：`auth/{authorizer.go,authorizer_test.go,regression_test.go}`、`middleware/{auth.go,auth_test.go}`、`router/{context_auth.go,context_auth_test.go}`、`app_auth.go`、`bootstrap/bootstrap.go`、`docs/architecture/auth.md`、`docs/manual/auth.md`、`docs/architecture/core-architecture.md`
- **依赖**：T5、T70
- **验收线**：`go test ./auth ./middleware ./router ./bootstrap -count=1` 与 `go test -race ./auth ./middleware -count=1` 全绿；provider 阻塞/取消/超时返回明确不可用而非放行或误导 403；provider error/panic 仍 deny；旧 `Check` 行为兼容；版本 bump/全量失效生效。
- **回归测试**：慢/阻塞 provider 超时取消、缓存读错误回退与 provider 错误、middleware 403/503 映射、panic 恢复、版本 bump/失效；**状态**：已实现

### T78 Cache 错误感知接口正式化（P1）

- **来源**：F-23（T70 仅提供可选 `ErrorAwareCache`，公共 `CacheInterface` 仍无 error 通道）
- **行为**：定义并实现下一代错误感知/context 读取契约（区分 hit/miss/unavailable/corrupt），内置四后端全部实现；为旧自定义驱动提供 adapter/兼容层与迁移文档；session、JWT refresh、permission、captcha、lock/queue 相关安全消费者迁移到统一错误返回；统一跨后端副本/损坏 payload 策略。
- **候选文件**：`cache/{cache.go,memory.go,ristretto.go,redis.go,database.go,compat.go,review_test.go}`、`session/{manager.go,session.go}`、`middleware/session.go`、`auth/{jwt.go,authorizer.go}`、`captcha/{image.go,behavior.go}`、`notification/notification.go`、`docs/architecture/cache.md`、`docs/manual/cache-redis-lock.md`
- **依赖**：T3、T63、T70
- **验收线**：`go test ./cache ./session ./middleware ./auth ./captcha ./lock ./queue -count=1` 与 `-race` 全绿；所有内置后端 unavailable/miss/corrupt 行为一致；旧接口兼容层行为明确；故障注入下所有安全消费者保持 fail-closed。
- **回归测试**：四后端 miss/hit/unavailable/corrupt；legacy 自定义驱动 adapter；session/JWT/permission/captcha/lock 故障注入；跨后端值隔离；**状态**：已实现

### T79 统一 Lease/Fencing 原语（P1）

- **来源**：F-22（T69 仅修最小正确性，尚无统一 lease/fencing 公共契约）
- **行为**：新增统一 lease 原语（owner token、TTL、bounded renew/release、heartbeat、lost context、`ErrLost`、可选 fencing token/递增 epoch）；lock/cron/session 复用；database queue lease 等需要 fencing 的写入路径支持校验 token/epoch，失权后拒绝旧 owner 的后续写入；保留现有公开 API 兼容层与文档。
- **候选文件**：`lease/{lease.go,lease_test.go,regression_test.go}`、`lock/lock.go`、`cron/scheduler.go`、`session/manager.go`、`queue/database.go`、相关回归测试、`docs/architecture/{lock.md,cron.md,session.md,queue.md}`、`docs/manual/cache-redis-lock.md`
- **依赖**：T37、T69
- **验收线**：`go test ./lease ./lock ./cron ./session ./queue -count=1` 与 `go test -race ./lease ./lock ./cron ./session ./queue -count=1` 全绿；慢临界区失权立即取消；旧 owner 无法续租/释放/写入；fencing token 递增且不可回退；现有 lock/cron/session 套件不回归。
- **回归测试**：TTL 级续租失败、并发 acquire/release、慢 handler、任务内 Stop、fencing token 旧 owner 写拒绝、数据库 lease 失权取消；**状态**：已实现

### T80 Per-Application 依赖实例化与 setter 收敛（P1）

- **来源**：F-03b/F-05（T73 已做进程级归属/回滚；policy/factory/seeder/crypt/logger/tracing/env/time 等默认全局仍并存，Application setter 仍可在 Provider 阶段替换依赖）
- **行为**：分两片落地：T80a（F-03b）将 policy/factory/seeder/crypt 默认、config/env、ID 策略/雪花 node、time/logger/tracing 等按 Application 实例化或显式作用域化，消除多 Application 串扰；T80b（F-05）将核心依赖改为构造期 `Options` 注入，移除/弃用运行期 setter，Provider 不再替换核心依赖；保留必要的兼容 shim 与迁移文档，不一次性重写全部能力包。
- **候选文件**：`bootstrap/{bootstrap.go,options.go,bootstrap_test.go,regression_test.go}`、`app.go`、`app_*.go`、`auth/policy.go`、`factory/factory.go`、`seed/seeder.go`、`crypt/cipher.go`、`logger/logger.go`、`tracing/tracing.go`、`database/{model.go,env.go}`、`config/config.go`、`docs/manual/{project-structure.md,bootstrap-config.md}`、`docs/architecture/core-architecture.md`
- **依赖**：T46–T49、T68、T73
- **验收线**：两片分别全绿并独立提交；并发/交替启停两个 Application 的时区/env/node/logger/tracing/policy/factory/seeder/crypt 互不影响；失败启动不覆盖已运行实例；Provider 阶段后/移除 setter 后无运行期替换入口；既有 `TestBootstrapProviderOverridesBeforeSeal*`/`TestConcurrentDependencySetters*` 等按迁移约定更新而非静默削弱。
- **回归测试**：多 Application 并发隔离（配置/时区/env/node/ID/logger/tracing/注册表）、失败回滚不覆盖、Provider 无法替换核心依赖、构造期 Options 注入、兼容 shim 边界；**状态**：已实现

### T81 真实 Broker 集成测试套件（P1/P2）

- **来源**：F-14b（T74 已明确 NSQ/RocketMQ 实验性边界；真实 broker 往返/重连/批量确认/多节点故障转移未验证）
- **行为**：提供环境变量/构建标签门控的真实 broker 集成测试与本地 compose 启动说明，覆盖 RabbitMQ/NSQ/RocketMQ：连接健康、断线重连、批量确认与重试、DLQ、投递顺序/幂等、NSQ 多 nsqd 故障转移、RocketMQ Probe/批量消费语义、优雅关闭；CI 无 broker 时明确 skip 并记录原因；根据真实验证结果更新驱动状态与文档，未验证前不宣称生产级可靠。
- **候选文件**：`queue/{integration_test.go,nsq.go,rocketmq.go,rabbitmq.go,cloud_test.go}`、`bootstrap/bootstrap_test.go`、CI/环境脚本、`docs/manual/queue.md`、`docs/architecture/queue.md`
- **依赖**：T13、T14、T58、T74
- **验收线**：`go test ./queue ./bootstrap -count=1` 全绿（无 broker 时集成用例 skip 且原因可见）；提供 broker 时集成套件全绿；文档如实记录已验证/未验证边界与运行方式；不把 mock 结果写成真实 broker 往返。
- **回归测试**：真实 broker 连接/重连/重试/DLQ/批量确认/NSQ failover/RocketMQ Probe/优雅关闭；无 broker CI skip 路径；**状态**：已实现（本环境无真实 broker，已执行 skip 路径与编译/行为测试；真实 broker 套件通过 `scripts/broker-integration.sh` 在具备 broker 的环境执行）

### T82 多代密钥环与重加密工具（P2）

- **来源**：F-28（当前仅 current + previous 两把 key，cookie HMAC 仅当前 cipher，无批量重加密）
- **行为**：增加 key id/ciphertext metadata、多代 keyring（轮换/验证顺序/显式错误）、cookie previous key HMAC 验证、批量 re-encrypt CLI（幂等、可回滚、dry-run、进度/失败记录）；保留现有两密钥轮换兼容读取；文档明确密钥备份与轮换流程。
- **候选文件**：`crypt/{cipher.go,encrypted.go,cipher_test.go}`、`cookie/{cookie.go,cookie_test.go}`、`config/{app.go,config.go,defaults.go}`、新增 CLI 命令文件、`docs/manual/{crypt.md,cookie.md}`、`docs/architecture/{crypt.md,cookie.md}`
- **依赖**：T16、T40
- **验收线**：`go test ./crypt ./cookie ./config ./cmd -count=1` 与 `go test -race ./crypt ./cookie -count=1` 全绿；多代轮换可解密旧数据/旧 cookie；re-encrypt 幂等且失败可回滚/续跑；缺失 key 明确拒绝启动/解密；旧 vN 兼容回归。
- **回归测试**：多代 keyring 加解密、轮换顺序、错误 key/缺失 key、cookie 旧 HMAC、批量重加密幂等/中断恢复/dry-run、CLI 参数校验；**状态**：已实现

### T83 驱动拆包与完整能力栈按需装配（P2）

- **来源**：F-04（云驱动与完整 `serve` 能力栈仍集中依赖/全量装配）
- **行为**：将可选云驱动/重 SDK 拆为可独立引入子包（或受控构建标签/注册表），最小 API 应用不依赖 Redis/JWT/i18n/云 SDK 即可启动；`serve` 支持按配置按需初始化无关能力；保留 `migrate/seed/routes:list` T65 最小 profile；更新生成项目依赖与构建说明，度量二进制体积/依赖图改善。
- **候选文件**：`queue/`、`filesystem/`、`sms/`、`mail/`、`cache/` 驱动注册边界、`bootstrap/{bootstrap.go,options.go}`、`scaffold/templates/go.mod.tmpl`、`docs/architecture/framework-overview.md`、`docs/manual/cli-scaffold.md`
- **依赖**：T8、T65
- **验收线**：最小 API 应用构建测试不引入无关驱动依赖；启用各能力时按配置装配成功；现有全量能力测试不回归；生成项目独立 `go build/test` 通过；文档明确默认/可选依赖。
- **回归测试**：最小应用依赖图/启动、按需装配各能力、生成项目构建、CLI 最小 profile 回归；**状态**：已实现

### T84 配置加载管线统一（P2）

- **来源**：F-20（Viper Config 与 Section[T] 双管线并存）
- **行为**：将内置 Config 与 Section[T] 收敛为单一配置加载/优先级/校验管线（或共享底层 loader 与快照），保持现有默认值/TOML/临时 `.env`/AXON_* 覆盖/`${VAR}`/duration/未知 section/动态 map key/大小写与错误路径兼容；提供迁移说明与兼容层。
- **候选文件**：`config/{config.go,section.go,section_loader.go,defaults.go,review_regression_test.go,section_test.go}`、`docs/manual/configuration.md`、`docs/architecture/framework-overview.md`
- **依赖**：T2、T62、T73
- **验收线**：`go test ./config ./bootstrap -count=1` 与 `go test -race ./config -count=1` 全绿；现有配置/ Section/环境变量/动态 key/错误路径测试全部保持；文档明确单一优先级模型；`.env` 隔离/临时恢复不回归。
- **回归测试**：默认/TOML/env 覆盖优先级、`${VAR}`、duration、Section 嵌套/环境变量暴露、非法 key/section、并发 Load 隔离；**状态**：已实现

### T85 云存储上传/校验/加密语义（P2/P3）

- **来源**：F-27 余项（T71 已修 local root-safe/原子写与 S3 TTL；云驱动高级上传语义未统一）
- **行为**：统一 OSS/COS/OBS/Kodo/S3 的流式上传/multipart 阈值、Content-Type/Content-Length 校验、校验和/ETag 语义、失败重试/清理与加密选项边界；明确各驱动 ACL/加密/分片支持矩阵，不支持的选项显式报错；保留 local 与 memory 行为。
- **候选文件**：`filesystem/{s3.go,oss.go,cos.go,obs.go,kodo.go,helpers.go,storage.go,cloud_test.go,storage_test.go}`、`docs/manual/storage.md`、`docs/architecture/storage.md`
- **依赖**：T10、T11、T71
- **验收线**：`go test ./filesystem ./config ./scaffold -count=1` 全绿；大文件流式/取消/失败清理测试；校验和/Content-Type/不支持 ACL/加密边界明确；不虚构云厂商线上往返结果。
- **回归测试**：mock/SDK 选项构造、multipart 阈值/流式取消/失败清理、size/checksum/content-type/ACL 不支持错误、现有 local/cloud 套件；**状态**：已实现

### T86 Event/Notification 资源与构建形态清理（P3）

- **来源**：F-31（WorkerPool eager 100 goroutine、queue bridge 丢 Message.ID、Notifier 依赖具体 `*websocket.Manager`）
- **行为**：WorkerPool 改为按需/上限内懒启动并验证退出无泄漏；事件队列 envelope 保留 `Message.ID` 与必要元数据；Notification 对 websocket 抽象为最小接口/适配器（保持公开构造函数兼容）；补充 goleak/契约测试。
- **候选文件**：`event/{workerpool.go,queue_bridge.go,event_test.go}`、`notification/{notification.go,notification_test.go}`、`app_notification.go`、`docs/architecture/{event.md,notification.md}`
- **依赖**：T15、T38
- **验收线**：`go test ./event ./notification -count=1` 与 `go test -race ./event ./notification -count=1` 全绿；空闲不常驻 100 goroutine；关闭后无 goroutine 泄漏；Message.ID 端到端透传；现有通知多通道/异步测试不回归。
- **回归测试**：goleak/关闭等待、lazy pool 高峰并发、queue bridge ID/headers 透传、Notifier 接口适配与多通道失败隔离；**状态**：已实现

### T87 数据绑定与 router 解耦（P3）

- **来源**：F-32（`database.FromRoute` 让数据层导入 gin/http）
- **行为**：把 route param/HTTP 依赖绑定适配移至 router/http 适配层（或注入 neutral 参数接口），`database` 仅保留纯数据查询/绑定 API；保留 `database.FromRoute` 兼容包装并将弃用说明写入文档，新增无 gin 依赖编译/接口测试。
- **候选文件**：`database/{bind.go,bind_test.go}`、`router/` 适配文件与测试、`docs/architecture/database.md`、`docs/manual/database.md`
- **依赖**：T34
- **验收线**：`go test ./database ./router -count=1` 全绿；database 包无 gin/http 直接依赖（依赖图/测试验证）；旧 `FromRoute` 兼容语义保持（404/内部错误 cause）；**状态**：已实现

---

## 暂不纳入本轮修改的清单（二次审核修订）

### 暂时不需要修改

| 问题 | 来源与位置 | 暂缓原因 | 后续验证方法 |
|---|---|---|---|
| `database.FromRoute` 让数据层导入 gin/http | `database/bind.go:1-36`（F-32） | 当前设计已明确且文档注明；非本轮阻塞，移动到 `router/http` 适配层需要额外包边界调整 | 后续若支持非 Gin 复用，增加无 gin 依赖的编译/接口测试 |
| Event WorkerPool 默认 eager 100 goroutine、队列桥接 envelope 丢失 Message.ID、Notification 构造参数为具体 `*websocket.Manager` | `event/workerpool.go:28-38`、`event/queue_bridge.go`、`notification/notification.go:41-73`（F-31） | 当前无已证实的核心功能故障；属于长期 API/资源形态优化 | 后续用 `goleak`/事件 ID 透传契约测试专项评估 |
| `Raw()` 健康探针存在的必要性 | `bootstrap/bootstrap.go:759-776`、`router/route.go:108-111` | 健康检查绕过 session/CSRF/限流是有意设计，已在 T50 限制 Raw 与安全元数据的危险组合 | 保留 `/healthz`、`/readyz` 现有契约测试 |

### 二次审核结论总表

> 审核方式：基于当前源码、既有测试和调用链的静态核验；本次未执行真实 NSQ/RocketMQ broker、多进程或故障注入测试，未把未运行结果写成通过。分类：**A=可真正延期的架构演进**；**B=公共 API 改造可延期，但当前必须满足正确性条件**；**C=涉及安全/数据一致性/跨实例串扰，不能无条件延期（已拆出 T69–T74）**。

| F 编号 | 事项 | 最终分类 | 当前版本处置 | 未来任务 |
|---|---|---|---|---|
| F-04 | 拆分云驱动子包、按需/惰性启动完整能力栈 | A | 保持 T65 的 CLI 最小 profile；不得宣称完整栈可惰性启动 | F-04 |
| F-05/D-5 | 移除 Application setter、统一依赖注入 | B | T68 已冻结运行期 setter；保留 Provider 阶段覆盖契约与测试 | F-05 |
| F-03b | 全局注册表/服务完全实例化 | C | 当前新增 **T73** 修归属/回滚；明确单运行时 Application 限制；全量 per-App DI 留后 | F-03b |
| F-20 | Viper `Config` 与 `Section[T]` 双管线合并 | A | 保留双管线及 T62 键大小写/环境变量契约 | F-20 |
| F-22 | Session/Cron/Lock 租约续期、并发 Stop 与失权 | C | 当前新增 **T69** 修最小正确性缺陷；统一 lease/fencing API 留后 | F-22 |
| F-23 | Cache 读错误与 miss 区分、安全路径 fail-closed | B/C | 公共 `CacheInterface` 签名改造可延期；当前新增 **T70** 保证 fail-closed | F-23 |
| F-25 | HTTPClient SSRF、重定向/响应上限 | C | 当前新增 **T72** 响应硬上限与可信 URL 边界；完整 SSRF/USRF 策略留后 | F-25 |
| F-26 | Authorizer `Check` 迁移到 context/error | B | 现状 provider 错误/nil deny；明确 provider 自超时与测试条件 | F-26 |
| F-27 | Filesystem symlink race/原子写/size/ACL/S3 TTL | C | 当前新增 **T71** 修本地安全写入与 S3 presign TTL | F-27 |
| F-28 | Crypt keyring/多代 key id/旧 cookie 兼容/重加密工具 | A | 保留 current+previous 两密钥轮换流程与文档限制 | F-28 |
| F-14b | NSQ/RocketMQ 真实 broker 可靠性边界 | C | 当前新增 **T74** 消除未验证生产假设/补配置校验；真实 broker 集成留后 | F-14b |

### 逐项审核结论

#### F-04 拆分全部云驱动为子包、按需/惰性启动完整能力栈

- **最终分类**：A 可真正延期（架构演进，非当前安全/正确性缺陷）。
- **判断依据**：`bootstrap/assemble` 当前仍按依赖顺序构造内置 DB/Redis/cache/JWT/queue/sms/mail/cron/websocket 等完整单例（`bootstrap/bootstrap.go` assemble 调用链）；注册在 `app.go`/`go.mod` 的驱动依赖集中。T65 已为 `migrate/seed/routes:list` 提供最小 profile，但 `serve` 仍是完整启动。没有发现需通过拆分立即修复的错误路径。
- **当前版本必须满足的条件**：不把完整 `serve` 启动描述为按需/惰性；`migrate/migrate:* / seed / routes:list` 必须继续走 T65 最小 profile 且不连接 Redis/启动无关组件；生成项目独立编译测试和 T65 回归保持通过。
- **未来任务与验收标准**：F-04 建立驱动注册表/可选子包边界；验收最小 API 应用无需 Redis/JWT/locale 可启动，依赖图/二进制体积下降，现有全量能力测试不回归。

#### F-05/D-5 Application 运行期依赖完全不可变、移除 setter、统一依赖注入

- **最终分类**：B 可延期公共 API/架构改造；当前正确性契约已由 T68 满足。
- **判断依据**：T68 已有 `Application.Seal` + 并发安全 `setDependency` 守卫（`app.go`），Provider 完成后/`serve` 启动后所有依赖 setter 返回带组件名的错误并记录日志，不修改运行实例；`SetCache` 使用 `notification.SetDefaultDedupStore` 保留 Provider 显式 `SetDedupStore`（包括 `nil` 关闭）。Provider 阶段 `SetDatabase/SetRedis/SetCipher/SetLogger` 的 split-brain 边界已在 T68 文档明确。
- **当前版本必须满足的条件**：保留 T68 的 `TestBootstrapProviderOverridesBeforeSeal...`、`TestBootstrapSetCachePreservesExplicitNotifierDedup`、`TestConcurrentDependencySetters...` 回归；Provider 阶段后不得重新开放 setter；`SetDatabase/SetRedis/SetCipher/SetLogger` 的适用范围必须在文档中保持明确，业务整体切换须使用配置/`Options` 或 Provider 重建相关组件。
- **未来任务与验收标准**：F-05 将全部核心依赖改为 `Options` 构造期注入、移除/弃用 setter；验收并发两个 Application 无全局串扰，Provider 无运行期替换入口；不以此任务为借口跳过 F-03b/T73 的当前归属修复。

#### F-03b 其余全局注册表/服务完全实例化

- **最终分类**：C 不能无条件延期；全量 per-Application 注入延后，当前必须做最小归属/回滚修复并写明限制。
- **判断依据**：仓库已支持/测试同进程多个 Application 的 lifecycle（`bootstrap/bootstrap_test.go` 多应用测试、`docs/manual/bootstrap-config.md`），但多个运行态仍是进程全局：`bootstrap/bootstrap.go:54-96` 单槽 `activeApp` + fallback；`database/model.go:18-42`、`database/env.go:7-15` 的 env/ID 策略/雪花节点；`logger` 与 `tracing` 全局；`config.Load` 的 `.env` 写入进程环境；`auth/policy.go`、`factory/factory.go`、`seed/seeder.go` 注册表；`time.Local`/Gin mode/默认 cipher 亦为进程级。既有失败路径还有：`tracing.Init(enabled=false)` 可关闭已有 provider，延迟文件 logger 的恢复可能指向已关闭 sink，雪花节点切换可能重复 ID，`closeApplication` 未恢复前一个 active app，`.env` 泄漏到后续 App。T46–T49/T68 只覆盖部分快照/生命周期，不等于并发隔离。
- **当前版本必须满足的条件**：实施 **T73** 的所有权/代数快照、tracing/logger 归属回滚、雪花节点切换唯一性、`.env` 隔离与关闭后 activeApp 处理；文档明确**生产/运行时一个进程只运行一个 Application**，多 Application 仅限顺序、无冲突内核配置的生命周期/测试，不得声称 `auth.Policy`/factory/seeder/crypt 全局注册表可隔离，也不得并发启动不同时区/env/node/logger/tracing 的 Application。
- **未来任务与验收标准**：F-03b 按能力引入 per-Application injection（含 policy/factory/seeder/ID/env/tracing/logger/config）；验收多实例并发启动、运行、关闭无串扰，A/B 的时区/env/node/logger/tracing/注册表互不影响，失败启动不覆盖已运行实例。

#### F-20 Viper `Config` 与 `Section[T]` 两套加载/优先级/校验管线合并

- **最终分类**：A 可真正延期（配置架构演进，无当前安全/正确性阻塞）。
- **判断依据**：`config/config.go`（Viper）与 `config/section_loader.go`/`section.go`（Section 类型化段）仍为双管线但职责清晰；T62 已规范内置动态 map key（大写显式报错）、Section 类型推导 env 路径、空/动态 map env 拒绝并补充测试，未发现当前可通过合并修复的故障。
- **当前版本必须满足的条件**：保留 T62 的大小写报错、`${VAR}`/duration/未知 section/嵌套合并测试；文档明确内置 `Config` 与业务 `Section[T]` 的合并优先级和 env 覆盖边界，不宣称单一加载器。
- **未来任务与验收标准**：F-20 统一为单一配置加载器/快照，兼容所有既有来源优先级、Section API 与错误路径；验收既有 config/section 套件全绿及迁移说明。

#### F-22 Session/Cron/Lock 分布式锁续租、Stop 重入与失权回调重构

- **最终分类**：C 不能无条件延期；统一 lease/fencing API 可延期，当前正确性缺陷必须由 **T69** 修复。
- **判断依据**：`cron/scheduler.go:262-288` 在 `Stop #1` 等待 `wait.Done()` 期间先置 `running=false`，第二个并发 `Stop` 会进入 `!running` 分支直接 `closeLeases`，在在途 job 未结束时释放 leader 锁；`Start` 与 `Stop` 的交接也可能留下旧续租租约；`acquireLease`（:305-335）不关闭已取消/失权旧租约；续租错误被日志后无限重试，超过 TTL 后旧实例可能继续执行而新实例已获锁；job 内同步 `Stop` 存在自等待风险。`lock/lock.go:100-200` 的 `startRenew` 忽略续租错误且失权只影响最终释放，`Do` 的临界区无法被取消/通知。`session/manager.go:24-26,300-323` 固定 30s 锁 TTL 无心跳，5s 等待与 TTL 未对齐，解锁错误被忽略；多实例重复执行/丢更新风险成立。
- **当前版本必须满足的条件**：实施 **T69** 的并发 Stop/Start 状态机、续租错误到 TTL 的 lost/取消、bounded renew/release、`DoContext` 失权取消与 session 锁续期/等待对齐；完成前不得把长于 TTL 的 critical section 或并发 `Stop/Start` 作为安全用法，job 必须响应 context 取消，self-Stop 行为须明确测试/文档。
- **未来任务与验收标准**：F-22 统一 lease heartbeat/lost context/fencing token 公共契约，覆盖所有消费者；验收慢临界区、并发 Stop/Start、Redis 断链与多实例租约测试。

#### F-23 Cache 接口区分 unavailable 与 miss、返回副本的统一接口改造

- **最终分类**：B/C：公共 `CacheInterface` 签名/统一错误返回可延期；当前安全与正确性缺陷不能无条件延期，必须由 **T70** 先修。
- **判断依据**：`cache/cache.go:66-74` 的 `Get/Has/GetAndDelete` 没有 error 通道；`cache/redis.go:57-61,86-95` 将连接/解码错误统一返回 miss，`cache/database.go:147-155,207-243` 同样把读故障当 miss。`session/manager.go:93-128,243-252` 读故障会创建新匿名 session；`session/session.go:114-164` 在非 fresh session 的 `load` 失败时置 `invalid` 并丢弃 pending delta 返回 nil；`middleware/session.go` 的 writer/SyncCookie 可在 Save 成功前写 `Set-Cookie`。`auth/jwt.go` 的 Refresh 用 `GetAndDelete` miss 做 reuse 检测，瞬时 Redis 故障可能误撤销 family。已确认限流 Redis 失败返回 503（`middleware/ratelimit_test.go`/bootstrap followup 测试），lock SetNX 错误返回错误，captcha 失败 deny，permission cache 读 miss 回退 provider（provider error deny）；这些路径需保持 fail-closed。
- **当前版本必须满足的条件**：实施 **T70** 的错误感知可选读取接口（不改变 `CacheInterface` 签名）：后端错误 vs 真 miss 可区分；session 故障时拒绝进入 handler/不伪造新 session/不提前发 cookie，Save 错误上抛；JWT 故障不撤销 family、真 miss 仍检测重放；permission provider/limit/captcha/lock 失败保持 fail-closed。
- **未来任务与验收标准**：F-23 将公共接口迁移为无歧义 error/context 返回并统一跨后端副本语义；验收 Redis/DB 故障不误判 miss、所有安全消费者 fail-closed、跨后端值拷贝一致。

#### F-25 HTTPClient SSRF allowlist、重定向策略、响应体硬上限

- **最终分类**：C 安全边界不能无条件延期；完整 SafeURL/重定向/DNS 公共策略留未来，当前必须由 **T72** 加响应硬上限并写明可信 URL 限制。
- **判断依据**：`httpclient/client.go:103-129` 使用 plain `http.Transport`/默认 `http.Client`，无 scheme/host/私网/回环/链路本地/云元数据校验，也没有 `CheckRedirect`/resty 重定向策略；`do`（:212-264）直接请求任意 URL，Go 默认最多跟随 10 次跨主机/HTTPS→HTTP 降级重定向且无 DNS 钉扎，用户 URL 可触发 SSRF/元数据访问/凭据转发。响应体在 `resp.Body()` 后只做 `bodySnippet` 截断（:245-252,355-365），完整 body 已进内存，无硬上限；`R(ctx)` 逃逸口无默认响应/URL 限制。现有文档没有明确的“不可信 URL 禁止”警告，当前延期理由“先通过文档警示”未落实。
- **当前版本必须满足的条件**：实施 **T72** 的 `max_response_bytes` 硬上限（超限快速失败、不重试、错误不读全量体）及 `docs/manual/httpclient.md`/架构/生成示例的**可信 URL 边界**：HTTPClient 仅允许服务端可信目标，禁止直接请求用户提供的 URL；若业务需要不可信 URL，必须由应用实现 allowlist/重定向/私网与 DNS 钉扎或等 F-25 完整策略。不得将当前客户端宣传为 SSRF-safe。
- **未来任务与验收标准**：F-25 增加 SafeURL/私网、回环、链路本地/云元数据拒绝，重定向逐跳校验/禁止降级，dial-time DNS 钉扎与敏感 header 策略，覆盖 `R()`；验收恶意 URL、重定向、DNS rebinding、超大响应测试。

#### F-26 RBAC Authorizer `Check` 向 context/error 返回迁移、version bump 管理 API

- **最终分类**：B 可延期公共 API 迁移；当前 fail-closed 行为必须保持，provider 自超时是当前约束。
- **判断依据**：`auth/authorizer.go:51-76` 对 nil identity/provider 返回 false；`permissions`（:101-119）provider 返回 error 时 `perms=nil` 导致 `Check` deny；cache 读错误当前落入 provider（以 provider 结果为权威），cache Set 失败被忽略但本次决策仍来自 provider；`middleware/auth.go:60-80` 的 Require 在 false 时中止；HTTP 链的 Recovery 捕获 provider panic 并返回 500 而不进入 handler。没有发现 provider 错误/缓存故障被当成 allow；限制是 `Check` 无请求 context/超时，使用 `context.Background()`，provider 可阻塞请求且错误与 403 不可区分，version 无运行时 bump API。
- **当前版本必须满足的条件**：保持以上 fail-closed 语义；业务 `PermissionProvider` 必须自行设置超时/取消边界，不能依赖 Authorizer 传入的 request context；自定义 `Authorizer` 必须在错误/异常时返回 false；补充 provider error/cache failure/panic 的 fail-closed 回归测试（纳入 F-26 或现有 auth 测试维护）。
- **未来任务与验收标准**：F-26 增加 context-aware `CheckContext`/`Check(ctx,...)(bool,error)`（兼容旧接口或按版本迁移）、middleware 区分 403 与 unavailable/503、缓存错误管理及 version bump/全量失效 API；验收 provider 超时/取消/错误均 fail-closed、全量失效正确。

#### F-27 Filesystem local Put size/ACL/原子写、symlink TOCTOU、S3 presign TTL 统一校验

- **最终分类**：C 不能无条件延期；T44 仅解决静态根目录隔离，当前必须由 **T71** 修复路径竞争、非原子写和 TTL。
- **判断依据**：`filesystem/local.go` 的 `resolve` 先做路径检查再 `os.OpenFile/Create/Remove/Rename`，检查与操作之间存在 symlink 替换竞态；`Put` 直接写目标文件（非临时文件+rename），忽略 `size`、`ctx`、ACL/content-type opts，失败会截断/丢旧对象；`Delete/Move/Copy` 受同类竞态影响。`filesystem/cos.go/kodo.go/obs.go/oss.go` 调用 `validateTTL`，但 `filesystem/s3.go` 的 `SignedURL/UploadURL` 未校验；`filesystem/regression_test.go` 对 local SignedURL 的 sub-second TTL 断言实际只是 `ErrUnsupported`，未覆盖 S3 TTL 边界。
- **当前版本必须满足的条件**：实施 **T71**：local 使用 root-safe 操作（`os.Root`/openat、不跟随 symlink）消除 TOCTOU；Put/Copy 临时文件+原子 rename、校验 size/context、失败保留旧对象；Delete/Move/Copy 不越界；local ACL 不支持时明确报错或实现明确权限语义而非静默；S3 presign 调用 `validateTTL` 并补真实离线 TTL 测试。完成前 local 不得作为不可信路径/并发攻击者下的安全存储边界。
- **未来任务与验收标准**：F-27 统一云驱动/本地 TTL、流式上传、multipart/校验和/内容类型与加密策略；验收 symlink race、越权删除、超大上传、失败保留、presign 过期测试。

#### F-28 Crypt keyring/多代密钥 id、cookie HMAC previous key 兼容、批量重加密工具

- **最终分类**：A 可真正延期（密钥管理能力演进，非当前缺陷）。
- **判断依据**：`crypt/cipher.go` 仅支持 current key + `AXON_APP_PREVIOUS_KEY` 两把密钥；密文前缀仅有 `v1`/`v2`，多代轮换后旧 key 不在 current/previous 时无法解密；`cookie/cookie.go` 的 HMAC 仅用当前 cipher，无 previous key 兼容；没有批量重加密工具。当前流程可以完成一次两阶段轮换，但不是无停机多代 keyring。
- **当前版本必须满足的条件**：轮换必须按“新 key 设为 current + 旧 key 设为 previous → 完成所有数据/Encrypted 字段重加密和业务 cookie 重新签发 → 确认无旧密文/旧 cookie 后再移除 previous”执行；不得在旧数据未迁移时连续旋转或丢弃旧 key；备份/回滚 key；文档明确 cookie 轮换会失效签名 cookie。
- **未来任务与验收标准**：F-28 增加 key id/ciphertext metadata、密钥环、cookie previous key 验证、批量 reencrypt CLI；验收多代轮换、旧 cookie 兼容、重加密幂等/回滚。

#### F-14b NSQ 多 nsqd 故障转移、RocketMQ 真实 broker Probe/批量确认语义

- **最终分类**：C 不能无条件延期“生产级可靠”假设；真实 broker 集成测试可延期，当前必须由 **T74** 明确未验证边界并补最小配置/就绪校验。
- **判断依据**：`queue/nsq.go` producer 仅创建单 nsqd 配置连接（无多 nsqd 故障转移契约），consumer 的 lookupd/nsqd 行为未做真实 broker 验证；`queue/rocketmq.go` 没有 `Probe` 方法，而 `bootstrap/bootstrap.go:471-481` 对非 `queue.Prober` 直接返回 nil，导致 RocketMQ 的 `/readyz` queue 检查静默健康；RocketMQ 消费批量确认/重试/断线语义只有 mock/构造测试；`queue/drivers.go:90-109` 的 production 校验对 RocketMQ 只检查 Endpoint，未校验 AccessKey/SecretKey 配对；`queue/cloud_test.go` 仅构造/配置/mock，没有真实 broker 往返。`docs/manual/queue.md` 已有“生产前集成验证”提示，但生产启动与 readiness 行为仍可能误导。
- **当前版本必须满足的条件**：实施 **T74**：RocketMQ production 校验 Endpoint + 凭据配对，NSQ 校验有效 nsqd 列表；production 使用 NSQ/RocketMQ 记录实验性/未验证警告；RocketMQ 不得被 `/readyz` 误报健康（实现可验证 Probe 或明确返回未验证错误）；文档/架构/生成配置标注实验性与未验证项（多 nsqd 故障转移、RocketMQ 批确认/DLQ/重连）。未通过业务独立真实 broker 验收不得宣称生产级可靠；不伪造真实 broker 测试结果。
- **未来任务与验收标准**：F-14b 在 CI/环境提供真实 RabbitMQ/NSQ/RocketMQ broker，增加连接健康/重连/节点故障/批量重试/DLQ/关闭契约测试；验收多 nsqd failover、RocketMQ Probe 与批量确认语义、断线重连；RabbitMQ 已在 T58 验证的边界保持不回归。

### 新增当前版本任务索引

- **T69（F-22，P1）**：文件 `lock/lock.go`、`cron/scheduler.go`、`session/manager.go` 及对应测试/文档；依赖 T18、T25、T37、T48、T57、T59；验收 `go test ./lock ./cron ./session -count=1` 与 `go test -race ./lock ./cron ./session -count=1`；回归并发 Stop/Start、续租失权、`DoContext`、session 锁。
- **T70（F-23，P1）**：文件 `cache/`、`session/`、`middleware/session.go`、`auth/jwt.go` 及测试/文档；依赖 T3、T25、T55、T63、T69；验收 `go test ./cache ./session ./middleware ./auth ./lock -count=1` 与 `-race`；回归错误感知 cache、session/cookie fail-closed、JWT family 保留。
- **T71（F-27，P1）**：文件 `filesystem/local.go`、`s3.go`、`helpers.go` 及测试/文档；依赖 T10、T11、T44；验收 `go test ./filesystem -count=1` 与 `-race`；回归 symlink race、原子写、size/ACL、S3 TTL。
- **T72（F-25，P1）**：文件 `httpclient/client.go`、`config/http.go`、`config/defaults.go`、测试/文档及 `scaffold/templates/examples/storage_http.go.tmpl`；依赖 T31；验收 `go test ./httpclient ./config ./scaffold -count=1` 与 `go test -race ./httpclient -count=1`；回归超大响应、配置校验、可信 URL 边界警示。
- **T73（F-03b，P1）**：文件 `bootstrap/bootstrap.go`、`logger/logger.go`、`tracing/tracing.go`、`database/model.go`、`config/config.go` 及测试/文档；依赖 T46、T47、T48、T49；验收 `go test ./bootstrap ./tracing ./logger ./database ./config -count=1` 与 `go test -race ./bootstrap ./logger ./tracing ./config -count=1`；回归所有权回滚、tracing/logger、雪花节点、`.env` 和 activeApp。
- **T74（F-14b，P2）**：文件 `queue/drivers.go`、`nsq.go`、`rocketmq.go`、`bootstrap/bootstrap.go`、测试/文档及配置模板；依赖 T13、T14、T58；验收 `go test ./queue ./bootstrap -count=1`；回归凭据配对、production 警告、readyz Probe、模板/文档边界。

---

## 整改阶段收尾验收（替换原收尾验收）

> 一键自动化入口:`scripts/verify-release.sh`(完整执行框架 build/vet/test/-race、生成项目 build/test/migrate/seed/serve/endpoints/SIGTERM 冒烟,以及 `go test ./integration -count=1 -v` 多实例入口;外部 Redis/broker 不可用时逐项打印 SKIP 原因,任何验证失败非零退出)。

```bash
# 1. 框架库全量检查
go build ./... && go vet ./... && go test ./... && go test -race ./...

# 2. 生成项目独立构建与运行（按 T45 确定的版本/replace 策略）
#    temp=$(mktemp -d); axon new example.com/verify; cd "$temp/verify"
#    go mod tidy && go build ./... && go test ./...
#    go run . migrate && go run . seed
#    启动 serve（独立端口）验证 /healthz /api/ping /openapi.json，SIGTERM 退出 0

# 3. 整改专项回归
go test ./bootstrap ./router ./session ./middleware ./config ./queue ./auth ./sms ./notification ./websocket ./cache ./scaffold ./lock ./cron ./filesystem ./httpclient ./tracing ./database -count=1
go test -race ./logger ./bootstrap ./router ./session ./middleware ./queue ./auth ./notification ./websocket ./lock ./cron ./filesystem ./httpclient ./tracing ./database -count=1

# 4. 多实例集成测试（CI 专用，Redis/DB/broker 可用时执行；不可用时必须跳过并记录原因）
#    2+ 进程：Redis Streams 重复/stream 长度、DB queue lease、cron/session 共享 Redis、WS bus、SIGTERM drain
```

覆盖验收结论必须记录：`go build`、`go vet`、`go test`、`go test -race`、生成项目独立 `go mod tidy/build/test/serve`、多实例集成测试（或明确环境不可用及跳过的测试列表）。任何一项失败都不得标记阶段完成。

---

## 阶段 7 · 后续治理规划（T88–T95，按优先级）

> 来源:对 T75-T87 实施结果的二次收口检查(源码行为、测试边界与依赖图)。本阶段不重做已完成任务;优先修复已验证的作用域回归与跨应用数据风险,再收口外部依赖/构建形态与遗留边界。每片仍按「独立提交、先补回归、只改候选文件清单」执行。

### 优先级总览

| 任务 | 等级 | 来源 | 主题 | 依赖 |
|---|---|---|---|---|
| T88 Application 时区与数据库作用域闭环 | **P1/P2** | T80a/T80b 收口 | cron 空时区继承 app.location、DB AutoMigrate/作用域残留全局 | T80 |
| T89 `crypt.Encrypted` 与 DB/App cipher 作用域绑定 | **P1/P2** | T80a/T82 收口 | 消除 GORM 加密字段对全局 `crypt.Default()` 的写/读串扰 | T80、T82 |
| T90 真实外部依赖验收与驱动状态收口 | **P1/P2** | T81/T85 未执行边界 | 真实 broker/云存储 CI 验收、RocketMQ Probe/重连语义与状态更新 | T81、T85 |
| T91 logger/gin 适配拆包与核心依赖图净化 | **P2** | T87 直接依赖残留 | `database` 经 logger 仍传递 gin；拆出 gin 适配器 | T73、T87 |
| T92 logger/tracing per-Application 与并发运行契约 | **P2/P3** | T80a 收口 | 消除 logger/tracing/gin mode 的进程全局串扰或明确单运行时契约 | T80、T91 |
| T93 剩余非核心 setter 收敛与 Options 构造期注入 | **P3** | T80b 兼容 shim | mail/sms/queue/filesystem/httpclient 等剩余 setter 迁移 | T80 |
| T94 可选驱动真正子包化与生成项目最小模板 | **P3** | T83 后续 | 从构建标签进一步到驱动子包/最小模板与 core-tag 测试覆盖 | T83、T91 |
| T95 `crypt:reencrypt` 备份日志原子性与生产保护 | **P3** | T82 可靠性余项 | 提交与备份写入崩溃窗口、生产执行保护、恢复校验 | T82 |

### T88 Application 时区与数据库作用域闭环（P1/P2）

- **来源**:T80a 停止修改进程全局 `time.Local` 后,`cron.New` 在 `cron.timezone=""` 时仍回退 `time.Local`(与 `config/cron.go` 注释“empty follows app.timezone”不一致);`database.AutoMigrate`/部分环境校验仍读取进程全局 `database.CurrentEnv`;`util/datetime` 默认 `nil` 仍使用 `time.Local`;多 Application 的时区、DB env/ID/node 仍存在隐式全局回退边界。
- **行为**:把 Application-scoped `app.Location()`/`database.Scope` 显式注入 cron 调度(空 `cron.timezone` 继承应用时区,非法时区保持明确错误/告警策略)、DB AutoMigrate/env 校验与相关文档路径;保留 `time.Local`/全局 database env 的兼容 shim 但不再作为 scoped DB/cron 的隐式来源;补齐多应用交替运行时区/环境/DB scope 回归。
- **候选文件**:`cron/{scheduler.go,scheduler_test.go}`、`bootstrap/{bootstrap.go,regression_test.go}`、`database/{migrate.go,scope.go,env.go,manager.go}`、`util/{datetime.go,datetime_test.go}`、`docs/manual/{cron.md,database.md}`、`docs/architecture/{cron.md,database.md,core-architecture.md}`
- **依赖**:T80
- **验收线**:`go test ./cron ./database ./bootstrap ./util -count=1` 与 `go test -race ./cron ./database ./bootstrap -count=1` 全绿;两个 Application 不同 `app.timezone` 下 cron 空时区按各自 location 调度、DB AutoMigrate/env 校验按各自 scope 工作,不依赖全局 `time.Local`;旧单应用/显式 `cron.timezone` 行为兼容。
- **回归测试**:cron 空/显式/非法时区、多应用时区交替、DB scope env/migrate guard、`util` location 默认与显式传入、失败回滚不污染其他应用;**状态**:已实现

### T89 `crypt.Encrypted` 与 DB/App cipher 作用域绑定（P1/P2）

- **来源**:T80a 增加了 `Application.CryptScope()`,但 `crypt.Encrypted.Value/Scan` 仍只读进程全局 `crypt.Default()`;两个 Application 使用不同 `app.key` 且同时持有加密模型连接时,后启动应用的 cipher 会覆盖先启动应用后续写入/扫描,存在跨应用写错密钥或解密失败的数据串扰风险。
- **行为**:让 GORM `crypt.Encrypted` 字段在数据库连接/语句作用域内绑定对应 Application 的 cipher(优先使用 DB scope/上下文;无 scope 时保留全局 `crypt.Default` 兼容);密文继续携带 key id/多代 keyring 语义,读取时按 metadata/keyring 明确失败(`ErrMissingKey`),写入使用所属 Application 当前 key;旧 global/`SetDefault` 调用与旧 vN 密文兼容;多应用并发创建/读取加密模型回归。
- **候选文件**:`crypt/{encrypted.go,cipher.go,scope.go,cipher_test.go}`、`database/{scope.go,gorm.go,manager.go,scope_test.go}`、`bootstrap/{bootstrap.go,regression_test.go}`、`docs/manual/{crypt.md,database.md}`、`docs/architecture/{crypt.md,database.md}`
- **依赖**:T80、T82
- **验收线**:`go test ./crypt ./database ./bootstrap -count=1` 与 `go test -race ./crypt ./database ./bootstrap -count=1` 全绿;两个不同 key 的 Application 并发写/读加密字段互不串扰;缺失/错误 key 返回明确错误;无 scope 的旧用法兼容。
- **回归测试**:双 Application 并发加密写入/读取、keyring 多代读取、DB scope 缺失回退、GORM Create/Update/Query 路径、旧 ciphertext vN 兼容、关闭/回滚不串扰;**状态**:已实现

### T90 真实外部依赖验收与驱动状态收口（P1/P2）

- **来源**:T81 明确当前环境无真实 RabbitMQ/NSQ/RocketMQ broker,仅验证 skip/编译/mock;T85 的 OSS/COS/OBS/Kodo multipart/ACL/SSE 只有 helper/mock 构造验证,未完成真实云/对象存储往返;RocketMQ `Probe` 当前固定返回 `ErrProbeUnverified`,NSQ/RocketMQ 仍标记实验性;T74/T81 文档明确未验证前不得宣称生产级可靠。
- **行为**:在具备 Docker/服务的 CI 或预发环境实际执行 `scripts/broker-integration.sh` 与新增/env 门控的真实云存储验收(S3/MinIO 必备,OSS/COS/OBS/Kodo 可选凭据);修复真实运行暴露的问题(连接重连/批量 ack/重试/DLQ/NSQ failover/RocketMQ 消费语义/云分片 Abort/校验和/ACL/SSE);若 RocketMQ SDK 仍无可靠 Probe,保留 fail-closed 并明确配置/探测策略;只在有真实执行记录后更新驱动“实验性/已验证”状态与文档。
- **候选文件**:`queue/{integration_test.go,nsq.go,rocketmq.go,rabbitmq.go}`、`filesystem/{s3.go,oss.go,cos.go,obs.go,kodo.go,cloud_integration_test.go}`、`scripts/{broker-integration.sh,docker-compose.brokers.yml,verify-release.sh}`、CI 配置、`docs/manual/{queue.md,storage.md}`、`docs/architecture/{queue.md,storage.md}`
- **依赖**:T81、T85
- **验收线**:真实 broker/云环境套件全部通过并保存 CI/验收日志;无环境时所有真实用例仍逐项 skip 并打印原因;文档准确区分“mock/helper 验证”与“真实环境验证”;不把 skip 写成往返通过。
- **回归测试**:真实 RabbitMQ/NSQ/RocketMQ 与可选云往返、故障/重连/重试/DLQ/Abort、无环境 skip 路径、驱动状态与模板文案一致性;**状态**:已实现(本地 Compose RabbitMQ 3.13/NSQ 1.3/RocketMQ 5.3.2 与 SeaweedFS S3 已实际执行通过;真实云厂商 OSS/COS/OBS/Kodo 无凭据显式 skip;生产故障注入/跨机网络分区仍属业务独立验收)

### T91 logger/gin 适配拆包与核心依赖图净化（P2）

- **来源**:T87 已移除 `database` 对 gin/`axon/http` 的直接 import,但 `database` 依赖 `logger`,而 `logger` 包内仍直接编译 gin 适配文件;实测 `go list -deps ./database` 仍包含 `github.com/gin-gonic/gin`,核心数据层依赖图未彻底净化。
- **行为**:把 gin 日志/恢复适配器从 `logger` 核心拆到独立子包/可选注册适配(如 `logger/ginadapter` 或构造期注入),`bootstrap`/`router` 显式安装;保持现有 `logger.GinLogger` 等公开兼容入口按弃用 shim 处理;确保核心包 `database`/`config`/`crypt` 等不通过 logger 传递 gin。
- **候选文件**:`logger/{logger.go,gin.go,ginadapter/*,logger_test.go}`、`middleware/{accesslog.go,recovery.go,accesslog_test.go}`、`router/`、`bootstrap/bootstrap.go`、`docs/manual/logger.md`、`docs/architecture/logger.md`
- **依赖**:T73、T87
- **验收线**:`go test ./logger ./database ./router ./bootstrap -count=1` 全绿;`go list -deps ./database` 不再出现 `github.com/gin-gonic/gin`;现有 gin 访问/错误日志行为与格式不回归。
- **回归测试**:logger 核心无 gin 编译、gin 适配器独立安装、database 依赖图断言、bootstrap/router 日志输出回归、兼容 shim 边界;**状态**:已实现

### T92 logger/tracing per-Application 与并发运行契约（P2/P3）

- **来源**:T80a 为 policy/factory/seeder/DB scope 做了实例化,但 `logger.L()`、tracing 全局 provider、Gin mode 等仍为进程级;T73 只保证失败回滚/关闭所有权,不保证两个同时运行的 Application 各自日志 sink、trace provider、Gin mode 完全不串扰。
- **行为**:明确并收口“多 Application 并发运行”契约:可选地为 Application 绑定独立 logger sink/日志中间件与 tracer provider 路由(或明确限制为单 active runtime 并在启动冲突时拒绝);消除/显式标注 Gin mode 等纯进程全局设置;保证交替关闭/重启不会错误关闭另一应用 sink/provider。
- **候选文件**:`logger/*`、`tracing/*`、`bootstrap/{bootstrap.go,serve.go,regression_test.go}`、`middleware/{accesslog.go,recovery.go,tracing.go}`、`docs/architecture/{core-architecture.md,logger.md,tracing.md}`、`docs/manual/bootstrap-config.md`
- **依赖**:T80、T91
- **验收线**:`go test ./logger ./tracing ./middleware ./bootstrap -count=1` 与相关 `-race` 全绿;两个 Application 交替/并发启动关闭时日志 sink、trace provider、关闭所有权互不覆盖;若保留进程级 Gin mode 则启动冲突/限制有明确错误与文档。
- **回归测试**:多应用 logger/tracing 生命周期与失败回滚、交替关闭、并发启动拒绝/隔离、Gin mode 边界;**状态**:已实现

### T93 剩余非核心 setter 收敛与 Options 构造期注入（P3）

- **来源**:T80b 仅冻结核心依赖 setter,`app_*.go` 仍保留 mailer/sms/queue/filesystem/httpclient/i18n/captcha/session/cookie/cron/validator/view/websocket/notifier 等非核心 `Set*` Provider 兼容入口;Provider 阶段替换能力与构造期 Options 注入双轨仍存在。
- **行为**:为剩余可替换能力补充 `bootstrap.Options` 构造期注入字段并在装配时优先使用;Provider 阶段非核心 setter 标记弃用/返回明确迁移错误,保留必要的兼容 shim 边界与测试;`bootstrap` 测试/示例迁移到 Options,避免运行期依赖 graph split-brain。
- **候选文件**:`bootstrap/{options.go,bootstrap.go,followup_test.go,regression_test.go}`、`app_*.go`、`docs/manual/bootstrap-config.md`、`docs/architecture/core-architecture.md`、相关 Provider 示例/测试
- **依赖**:T80
- **验收线**:`go test ./bootstrap ./notification ./filesystem ./mail ./sms ./queue -count=1` 全绿;非核心能力通过 Options 注入生效且 Provider 阶段 setter 拒绝/迁移提示明确;既有手动 Application 构造兼容路径有测试;文档列出迁移表。
- **回归测试**:Options 注入对象身份、Provider setter 边界、默认构造不泄漏、兼容 shim 与旧构造路径;**状态**:已实现

### T94 可选驱动真正子包化与生成项目最小模板（P3）

- **来源**:T83 使用 `-tags axon_core` 粗粒度排除云/外部队列驱动并新增 `minimal` 包,但驱动仍与核心包同目录,`go test -tags axon_core ./filesystem` 因整文件 tag 变为无测试,`axon new` 仍只生成完整能力模板;生成项目默认仍引入/编译全量驱动。
- **行为**:将可选云存储/云短信/云邮件/外部队列驱动拆为可独立 import 的子包或细粒度注册包(或至少拆分 core/cloud 测试文件,保证 core tag 有真实测试);为 `axon new` 增加 `--minimal` 模板(基于 `minimal` 包、独立 go.mod/README/配置),或生成项目提供明确可选驱动导入注册方式;更新依赖图/二进制度量脚本。
- **候选文件**:`filesystem/`、`sms/`、`mail/`、`queue/` 驱动与测试文件、`scaffold/{scaffold.go,templates/*,templates_minimal/*}`、`cmd/new.go`、`scripts/measure-minimal.sh`、`docs/manual/cli-scaffold.md`、`docs/architecture/framework-overview.md`
- **依赖**:T83、T91
- **验收线**:`go test ./... -count=1`、`go build -tags axon_core ./...`、`go test -tags axon_core ./filesystem ./sms ./mail ./queue -count=1` 全绿且 core tag 有实际测试覆盖;生成默认与最小项目均独立 `go mod tidy && go build ./... && go test ./...` 通过;度量记录依赖图/体积变化。
- **回归测试**:驱动子包/标签构建、core tag 测试覆盖、最小模板生成/构建/测试、默认模板回归、度量脚本;**状态**:已实现

### T95 `crypt:reencrypt` 备份日志原子性与生产保护（P3）

- **来源**:T82 的 `crypt:reencrypt` 在每批事务提交后才追加 `--backup-file` JSONL;进程在“DB commit 已成功但备份文件尚未落盘”窗口崩溃会丢失该批回滚记录;生产环境执行缺少类似 migrate/seed 的显式确认边界;回滚文件中列/映射一致性校验仍可加强。
- **行为**:保证重加密提交与备份记录一致(备份先 durably 写入/临时文件+fsync/事务日志或 DB journal 表,失败补偿;或引入可恢复 checkpoint),补充 rollback 文件跨批/损坏/字段不匹配校验;为 production 增加危险操作保护/显式 `--force`(或明确文档策略),保留 dry-run/幂等/续跑语义。
- **候选文件**:`bootstrap/{reencrypt.go,reencrypt_test.go}`、`docs/manual/crypt.md`、`docs/architecture/crypt.md`
- **依赖**:T82
- **验收线**:`go test ./bootstrap ./crypt -count=1` 与 `go test -race ./bootstrap ./crypt -count=1` 全绿;模拟提交后备份写入失败/进程中断可恢复或明确拒绝且不产生不可回滚静默变更;rollback 校验和 production guard 测试通过。
- **回归测试**:备份持久化失败补偿/恢复、JSONL 损坏/字段不匹配/重复记录、production guard、dry-run/幂等/回滚/续跑不回归;**状态**:已实现

---

## 阶段 8 · 后续治理规划（T96–T100，按优先级）

> 来源：T90/T94/T95 收口后再次检查源码、真实依赖验收与生命周期实现。阶段 8 不重复阶段 7 已完成修复，聚焦真实依赖的可观测性/状态准确性、云存储能力边界、长期运行资源所有权、可选驱动真正按需拆分，以及 reencrypt 崩溃尾部恢复。每片仍按「独立提交、先补回归、只改候选文件清单」执行。

### 优先级总览

| 任务 | 等级 | 来源 | 主题 | 依赖 |
|---|---|---|---|---|
| T96 外部队列 Probe 与驱动状态收口 | **P2** | T74/T81/T90 | RocketMQ Probe 仍固定未验证、NSQ Probe 仅首个 producer、生产警告与本地真实验收记录不一致 | T74、T81、T90 |
| T97 云存储高级能力与可选云真实凭据验收 | **P2/P3** | T85/T90 | Kodo 不支持分片/流式、OBS 不支持 SSE，OSS/COS/OBS/Kodo 只有 helper/mock 验证 | T85、T90 |
| T98 作用域/密钥注册表生命周期清理 | **P3** | T88/T89 | `dbScopeRegistry`/`keyIDRegistry` 永久持有已关闭 DB/Application cipher | T88、T89 |
| T99 可选驱动真正子包化与细粒度按需注册 | **P3** | T83/T94 | `axon_core` 仍按整包粗粒度排除全部云/broker 驱动，默认生成项目仍全量依赖 | T83、T94 |
| T100 `reencrypt` WAL 分段/崩溃尾部恢复增强 | **P3** | T95 | 单批 fsync 已消除 commit 后丢日志窗口，但 OS 崩溃写半行仍会使整份 JSONL rollback 拒绝 | T95 |

### T96 外部队列 Probe 与驱动状态收口（P2）
- **来源**：T74/T81/T90 后 `rocketMQQueue.Probe` 仍固定返回 `ErrProbeUnverified`，`/readyz` 在 production 使用 RocketMQ 时永远 503；NSQ Probe 只检查首个 nsqd 的 producer 连接，不覆盖其他 nsqd/lookupd/consumer 边界；bootstrap production 警告仍写“未在真实 broker 验证”，与 T90 已执行本地 Compose RabbitMQ/NSQ/RocketMQ 的记录不一致。
- **行为**：为 RocketMQ 实现可验证 Probe 或明确的配置化探测策略（默认保持 fail-closed；若 SDK 无可靠健康检查，则提供明确 opt-in 配置并在 `/readyz` 输出可诊断状态）；NSQ Probe 覆盖全部配置 nsqd（producer 建连/写入边界）并明确不声称覆盖 consumer/lookupd/集群故障转移；按 T90 真实验证结果更新 production 警告/文档为“本地实连已回归，跨机故障注入/长期稳定性需业务验收”，不得删除失败保护。
- **候选文件**：`queue/{drivers.go,nsq.go,rocketmq.go,cloud_test.go,integration_test.go}`、`config/queue.go`、`config/defaults.go`、`scaffold/templates/config.toml.tmpl`、`bootstrap/{bootstrap.go,bootstrap_test.go}`、`docs/manual/queue.md`、`docs/architecture/queue.md`
- **依赖**：T74、T81、T90
- **验收线**：`go test ./queue ./bootstrap ./config -count=1` 与 `go test -race ./queue ./bootstrap -count=1` 全绿；`scripts/broker-integration.sh` 仍可运行并通过；RocketMQ/NSQ Probe 各状态有确定测试；production 警告/文档准确区分本地实连验证与生产级故障转移未验证；`/readyz` 不会静默健康。
- **回归测试**：RocketMQ 探针成功/失败/超时/未验证策略、NSQ 多 nsqd Probe、无 broker skip、生产警告日志、readyz 503 行为；**状态**:已实现

### T97 云存储高级能力与可选云真实凭据验收（P2/P3）
- **来源**：T85 明确 Kodo 不支持 unknown-length/超过 16 MiB multipart、OBS 不支持 SSE AES256；T90 仅对 SeaweedFS S3 执行了真实往返，OSS/COS/OBS/Kodo 真实凭据路径仍只有 helper/mock 构造验证。
- **行为**：补齐 Kodo 分片上传/未知长度流式能力（或确认 SDK 限制并把错误边界/替代流程写入契约）；评估并实现 OBS 服务端加密支持（或明确永久不支持与迁移建议）；为 OSS/COS/OBS/Kodo 增加 SDK 级 HTTP mock 或可注入 transport 测试覆盖 multipart 分片/重试/Abort、checksum、ACL/SSE、Copy/Move/List 分页；扩展 env-gated 真实云验收说明与脚本，能提供凭据时逐项执行并记录结果，无凭据时保持显式 skip，不把 mock 写成云厂商真实结论。
- **候选文件**：`filesystem/{kodo.go,obs.go,helpers.go,storage.go,cloud_upload_test.go,cloud_integration_test.go}`、`scripts/storage-integration.sh`、`docs/manual/storage.md`、`docs/architecture/storage.md`
- **依赖**：T85、T90
- **验收线**：`go test ./filesystem -count=1` 与 `go test -race ./filesystem -count=1` 全绿；能力矩阵与真实实现一致；新增 Kodo/OBS 能力测试和 OSS/COS/OBS/Kodo 出错/取消/分片清理回归；真实云环境（若提供凭据）验收记录如实入文档，无凭据 skip 原因可见。
- **回归测试**：Kodo 16 MiB+ 分片/流式、OBS SSE 或明确拒绝、各云 multipart 重试/Abort/checksum mismatch、ACL/SSE 能力边界、无凭据 skip；**状态**:已实现

### T98 作用域/密钥注册表生命周期清理（P3）
- **来源**：T88 的 `database.dbScopeRegistry sync.Map` 以 `*gorm.DB` 为 key 永久保存 Scope；T89 的 `crypt.scope.go` `keyIDRegistry map[string]*Cipher` 永久持有所有创建过的 cipher（含密钥与 keyring），长期运行/多 Application 启停会保留已关闭 DB 与旧 cipher，且缺少显式所有权释放。
- **行为**：为 DB Scope 注册表提供与 `database.Manager.Close`/Application close 绑定的注销/最终清理语义（同时保证同一 DB 存活期间 `ScopeForDB`/AutoMigrate 可用）；为 crypt key-id 注册表增加引用/作用域所有权，在 Application 关闭时移除本应用独占 cipher，保留仍被存活 keyring/Scope 引用的 key id 用于旧密文读取；避免清理与并发读写竞态；若保留兼容全局 `ApplyScope`/`NewCipher` 调用则明确其生命周期与可观测测试接口。
- **候选文件**：`database/{scope.go,manager.go,gorm.go,scope_test.go}`、`crypt/{scope.go,cipher.go,encrypted.go,cipher_test.go}`、`bootstrap/{bootstrap.go,regression_test.go}`、`docs/architecture/database.md`、`docs/architecture/crypt.md`
- **依赖**：T88、T89
- **验收线**：`go test ./database ./crypt ./bootstrap -count=1` 与 `-race` 全绿；应用/Manager 关闭后注册表不继续持有对应对象（可通过测试清理钩子/弱引用计数/可观测长度验证）；双应用交替关闭后存活应用旧密文仍可读、已关闭应用独占 key id 正确清理；无并发 map race。
- **回归测试**：DB Scope 注销后 AutoMigrate 回退行为、重复 ApplyScope/SetScope、cipher 共享 keyring 引用计数、应用交替关闭后 v3 解密、并发读写清理；**状态**:已实现

### T99 可选驱动真正子包化与细粒度按需注册（P3）
- **来源**：T83/T94 已增加 `-tags axon_core` 与 `axon new --minimal`/核心驱动测试，但可选云存储、云短信、云邮件和 NSQ/RocketMQ/RabbitMQ 驱动仍与核心包同目录，`axon_core` 只能整组粗粒度排除；生成项目完整模板仍默认编译全部第三方 SDK。
- **行为**：将可选驱动拆为可独立 import 的驱动子包/注册包，或提供按驱动细粒度构建标签与显式注册入口（`filesystem.RegisterS3` 等类似边界）；生成项目明确可选驱动导入注册方式（默认完整模板保持行为兼容）；保持 `minimal` 模板与 core tag 测试真实覆盖；更新 `scripts/measure-minimal.sh` 展示完整/核心/驱动子包的依赖图和二进制差异。
- **候选文件**：`filesystem/`、`sms/`、`mail/`、`queue/` 的驱动与测试文件/新子包、`scaffold/{scaffold.go,templates/*,templates_minimal/*,integration_test.go}`、`scripts/measure-minimal.sh`、`docs/manual/cli-scaffold.md`、`docs/architecture/framework-overview.md`
- **依赖**：T83、T94
- **验收线**：`go test ./... -count=1`、`go build -tags axon_core ./...`、`go test -tags axon_core ./filesystem ./sms ./mail ./queue -count=1` 全绿；可选驱动可独立导入/按需编译且默认行为不回归；生成完整与最小项目 `go mod tidy && go build ./... && go test ./...` 通过；度量脚本输出新旧依赖/体积对比。
- **回归测试**：驱动注册/构建标签组合矩阵、core tag 测试、默认驱动行为、生成项目默认与 minimal 模板、度量脚本；**状态**:已实现

### T100 `reencrypt` WAL 分段/崩溃尾部恢复增强（P3）
- **来源**：T95 在提交前整批写入并 fsync 备份日志、事务失败截断，消除了“commit 成功后日志丢失”窗口；但操作系统崩溃或断电可能留下尾部半行 JSONL，当前 rollback 校验会因损坏整份文件拒绝，且缺少备份文件分段/checkpoint 恢复能力。
- **行为**：为备份日志增加崩溃尾部恢复/分段或 checkpoint 机制（例如每批独立 segment 临时文件 fsync+rename，或明确校验只允许并修复尾部不完整行；不得静默跳过中间损坏行）；保持与现有 `--backup-file`/`--rollback-file` JSONL 契约兼容；新增崩溃点注入测试覆盖备份写入中/rename 前/commit 前后/进程重启恢复；生产 `--force`、dry-run、幂等、续跑语义保持。
- **候选文件**：`bootstrap/{reencrypt.go,reencrypt_test.go}`、`docs/manual/crypt.md`、`docs/architecture/crypt.md`
- **依赖**：T95
- **验收线**：`go test ./bootstrap ./crypt -count=1` 与 `go test -race ./bootstrap ./crypt -count=1` 全绿；模拟尾部半行/分段中断可明确恢复或拒绝且不会静默丢失中间记录；rollback 跨批校验和既有测试保持通过。
- **回归测试**：尾部半行恢复、中间损坏拒绝、分段/重命名失败补偿、重复/乱序/字段不匹配、dry-run/幂等/续跑/生产 guard 不回归；**状态**:已实现

---

## 阶段 9 · Bootstrap 架构拆分规划（T101–T107）

> 设计依据：[docs/architecture/bootstrap.md](../architecture/bootstrap.md)。目标是把当前约 8522 行的 `bootstrap` 包按职责拆为薄公共 facade + 7 个内部包，保留全部公开 API、启动顺序、close hook 所有权、多 Application 语义和 CLI 行为。禁止把能力包合并进 `bootstrap`，禁止内部包反向 import 公共 `bootstrap`，也不引入 DI 容器/隐式反射装配。任务是依赖顺序执行，不要求与阶段 8 的 T96-T100 混合提交。

### 优先级总览

| 任务 | 等级 | 目标包/边界 | 主题 | 依赖 |
|---|---|---|---|---|
| T101 | **P2** | `bootstrap/options` + public facade 基线 | Options 类型独立、公共 API 兼容清单、拆分前基线与依赖门禁 | 无 |
| T102 | **P2** | `bootstrap/internal/runtime` | active app/epoch/boot lock/serving Gin mode/fallback lifecycle 收口 | T101 |
| T103 | **P2** | `bootstrap/internal/configcheck` + `bootstrap/internal/routerwire` | 配置安全校验、Router/健康/静态/API docs runtime 汇聚 | T102 |
| T104 | **P2/P3** | `bootstrap/internal/assemble` | 412 行能力装配拆为显式阶段方法，full/minimal 共享关闭契约 | T103 |
| T105 | **P2/P3** | `bootstrap/internal/bootflow` | 启动 profile 调度、logger/tracing 实例、Providers/Seal/失败回滚编排 | T104 |
| T106 | **P3** | `bootstrap/internal/cli` + `bootstrap/internal/reencrypt` | CLI 命令层与 720 行 reencrypt 域独立出公共包 | T105 |
| T107 | **P3** | `bootstrap` facade / tests / docs | 测试分层、facade 薄化、复杂度与依赖门禁、文档收口 | T106 |

### T101 公共 Options 与 bootstrap facade 基线（P2）
- **来源**：`bootstrap/options.go` 定义 99 行公共入口配置，当前被装配、CLI、bootflow 等所有逻辑共用；拆分前需要锁定外部公共 API 和 Options 类型身份，避免内部包迁移改变调用方编译兼容。
- **行为**：新增 `bootstrap/options` 包承载 `Options` 定义，公共 `bootstrap.Options` 使用类型别名保持 composite literal/赋值/函数签名兼容；在 `docs/architecture/bootstrap.md` 固化目标 DAG/包职责/复杂度门禁；新增公共 facade 编译基线测试与拆分前 `wc -l`/`go list -deps ./bootstrap`/`go list -deps ./cmd` 度量记录；不改变任何运行时行为。
- **候选文件**：`bootstrap/options.go`、`bootstrap/options/options.go`、`bootstrap/facade_test.go`、`docs/architecture/bootstrap.md`、`docs/architecture/core-architecture.md`、`docs/README.md`、`scripts/measure-minimal.sh`（或新 `scripts/measure-bootstrap.sh`）
- **依赖**：无（建议先于阶段 8 任务执行或独立执行）
- **验收线**：`go test ./bootstrap ./cmd -count=1` 全绿；`clients`仍可写 `bootstrap.Options{...}` 且所有原公开函数签名不变；公共包不再需要 import `bootstrap` 内部实现即可使用 Options 类型；度量基线入文档。
- **回归测试**：Options 字段/类型别名编译、原有 bootstrap CLI/生成项目编译、拆分前后依赖文件列表对比；**状态**:已实现

### T102 Runtime 生命周期与 serving Gin mode 收口（P2）
- **来源**：`bootstrap/bootstrap.go` 同时持有 `bootMu`、`globalEpoch`、`globalOwnershipMu`、`activeMu/activeApp`、`servingMu/servingApps`、`fallbackApp` 及 package shims/wrapper，锁和生命周期所有权混在启动主流程中。
- **行为**：新增 `bootstrap/internal/runtime`，集中管理 boot 串行锁、全局 epoch/ownership、active Application、fallback lifecycle、package shim 目标选择、serving app 与 Gin mode 冲突检测；公共 `bootstrap.OnClose/RegisterProbe/RunCloseHooks/RunProbes` 仅做薄委托；保留 T73/T80/T92 的失败回滚、多 Application 隔离和 `gin mode is process-global` 错误语义；禁止任何包级新全局锁回流 facade。
- **候选文件**：`bootstrap/bootstrap.go`、`bootstrap/lifecycle.go`、`bootstrap/internal/runtime/{registry.go,serving.go,shims.go,*_test.go}`、`bootstrap/t92_gin_test.go`、`bootstrap/bootstrap_test.go`、`bootstrap/regression_test.go`
- **依赖**：T101
- **验收线**：`go test ./bootstrap ./bootstrap/internal/runtime -count=1` 与 `-race` 全绿；失败启动恢复、多应用交替关闭、并发 Bootstrap 串行、Gin serving mode 冲突测试全通过；公共 API 无变化。
- **回归测试**：activeApp/epoch/fallback 委托、并发 Bootstrap、失败回滚、包级 shim 忽略已关闭 app、双应用 logger/tracing 关闭隔离、Gin mode 冲突；**状态**:已实现

### T103 配置安全校验与 Router wire 边界（P2）
- **来源**：`bootstrap.go` 混有 `validateConfig`/trusted proxies/`validateRoutes`/`createRouter`/`finalizeRouter`/健康检查/静态文件/API docs runtime；配置安全和 HTTP 装配职责没有独立边界。
- **行为**：新增 `bootstrap/internal/configcheck`（production/安全/配置段校验、trusted proxies、API docs 配置校验，保留所有错误文本与边界）；新增 `bootstrap/internal/routerwire`（Router 创建、固定中间件顺序、auth/perm 工厂注入、WebSocket/i18n/validator/service injector、health 路由、API docs runtime、route materialize/validate、静态文件 root-safe handler）；装配默认值通过小型显式结构/参数传递，不依赖 `internal/assemble`，不反向 import public bootstrap；保持 Router/middleware 行为完全一致。
- **候选文件**：`bootstrap/bootstrap.go`、`bootstrap/apidocs.go`、`bootstrap/internal/configcheck/*`、`bootstrap/internal/routerwire/*`、`bootstrap/*_test.go`、`docs/architecture/core-architecture.md`
- **依赖**：T102
- **验收线**：`go test ./bootstrap ./bootstrap/internal/configcheck ./bootstrap/internal/routerwire ./router ./middleware -count=1` 与 `-race` 全绿；现有配置错误文本、API docs 生产禁用、静态目录逃逸、路由契约/健康检查测试不回归；Router 不 import 能力装配包。
- **回归测试**：production 安全校验、API docs 配置/注册、中间件顺序、服务注入器、Raw+Auth 拒绝、路由冲突、/healthz /readyz、静态 root/symlink；**状态**:已实现

### T104 能力装配器阶段化（P2/P3）
- **来源**：`bootstrap.go:753` 的 `assemble` 约 412 行，连续构造 cipher/cookie/database/redis/cache/auth/filesystem/httpclient/queue/event/i18n/validator/captcha/sms/mail/session/view/cron/websocket/notifier 并穿插 Options 分支、错误返回、close hook 与 tracing/event 绑定，难以局部理解与修改。
- **行为**：新增 `bootstrap/internal/assemble`；按依赖顺序拆为显式阶段方法（`setupCipherCookie`、`setupDatabaseRedisCache`、`setupAuthFilesystem`、`setupHTTPQueueEvent`、`setupMessaging`、`setupRealtime`），由 `Assembler.Run()` 固定顺序调用；`assembleMinimal` 迁入同包 `minimal.go`；装配结果通过小型 `Result`/`Defaults` 值结构返回给 bootflow/routerwire；保留 Options 注入跳过默认构造、同名组件关闭、queue tracing 时机、close hook LIFO 与所有注释约定；不引入容器或反射。
- **候选文件**：`bootstrap/bootstrap.go`、`bootstrap/internal/assemble/*`、`bootstrap/options/options.go`、`bootstrap/followup_test.go`、`bootstrap/regression_test.go`、`bootstrap/ondemand_test.go`、`docs/architecture/bootstrap.md`
- **依赖**：T103
- **验收线**：`go test ./bootstrap ./bootstrap/internal/assemble -count=1` 与 `-race` 全绿；Options 注入身份、默认构造跳过、close hook 顺序、partial boot 失败清理、queue/event/notifier 绑定测试全部通过；`assemble` 入口不再存在 400 行级单函数。
- **回归测试**：全核心与非核心 Options 注入、能力构造依赖顺序、失败关闭清理、minimal profile、queue tracing/event dispatcher/notifier dedup、on-demand 关闭能力；**状态**:已实现

### T105 Bootflow 启动编排与公共 facade 薄化（P2/P3）
- **来源**：`bootstrapWithProfile` 约 293 行，混有配置加载/Configure、logger/tracing instance 安装、runtime activate/serving、assemble、Providers、Seal、失败回滚与 tracing/logger ownership；拆分内部边界后仍需一个清晰编排器承载完整启动事务。
- **行为**：新增 `bootstrap/internal/bootflow` 负责 profile 调度（full/minimal）、配置加载与 ConfigSections、Application 作用域与环境、logger/tracing per-App 实例安装与关闭回滚、runtime activate/restore、调用 assemble/routerwire、Providers/Seal/路由 materialize、失败路径按全局 epoch 恢复；公共 `bootstrap.Bootstrap`（及 minimal profile 入口）只做薄 facade 委托；删除旧 `bootstrapWithProfile` 巨函数，不改变启动步骤编号/顺序和错误语义。
- **候选文件**：`bootstrap/bootstrap.go`、`bootstrap/internal/bootflow/{flow.go,config_load.go,logger_trace.go,providers.go,*_test.go}`、`bootstrap/t92_test.go`、`bootstrap/bootstrap_test.go`、`docs/architecture/bootstrap.md`
- **依赖**：T104
- **验收线**：`go test ./bootstrap ./bootstrap/internal/bootflow -count=1` 与 `-race` 全绿；失败启动全局快照恢复、多 Application logger/tracing 隔离、tracing 实例关闭、SealCore/Providers/Seal 边界、完整与 minimal profile 行为不回归；`bootstrap.go` 不再包含装配/路由器/校验大段实现。
- **回归测试**：配置失败/Configure 失败/Provider 失败回滚、双应用 timezone/cipher/database/logger/tracing/cron 隔离、Gin mode serving 冲突、minimal CLI 命令；**状态**:已实现

### T106 CLI 命令层与 reencrypt 独立域拆分（P3）
- **来源**：`run.go/serve.go/migrate.go/seed.go/keygen.go/routes.go/apidocs.go` 与启动 facade 混在同一包；`reencrypt.go` 720 行（Cobra + 批量事务 + JSONL 备份 + rollback）属于独立加密迁移工具，直接放大 bootstrap 包。
- **行为**：新增 `bootstrap/internal/cli`，全部内建命令、lazy boot、afterLoad、teardown wrapping、serve 优雅关闭通过显式 `cli.Params`/boot 回调注入，`internal/cli` 不 import public `bootstrap` 或 `internal/bootflow`；新增 `bootstrap/internal/reencrypt`，迁移全部 reencrypt command/engine/journal/rollback 与测试，保留 T95 的 pre-commit fsync、截断补偿、rollback 校验、production `--force` 与 `--dry-run`；公共 `bootstrap.Run/NewRootCommand` 保持原签名委托 CLI；删除旧 `reencrypt.go`。
- **候选文件**：`bootstrap/run.go`、`bootstrap/serve.go`、`bootstrap/migrate.go`、`bootstrap/seed.go`、`bootstrap/keygen.go`、`bootstrap/routes.go`、`bootstrap/apidocs.go`、`bootstrap/reencrypt.go`、`bootstrap/internal/cli/*`、`bootstrap/internal/reencrypt/*`、`bootstrap/run_test.go`、`bootstrap/reencrypt_test.go`、`docs/architecture/core-architecture.md`
- **依赖**：T105
- **验收线**：`go test ./bootstrap ./bootstrap/internal/cli ./bootstrap/internal/reencrypt ./cmd -count=1` 与 `-race` 全绿；`bootstrap.Run/NewRootCommand`/所有内建 CLI 参数、lazy boot、业务命令 teardown、migrate/seed production guard、reencrypt 全部行为不回归；`bootstrap` 包不再包含批量事务/rollback/rollback journal 实现。
- **回归测试**：CLI 命令注册/参数/lazy boot/teardown、migrate/seed/keygen/routes/docs、serve lifecycle/SIGTERM、reencrypt 幂等/rollback/备份失败/生产 guard、生成项目 CLI 编译；**状态**:已实现

### T107 测试分层、依赖门禁与文档收口（P3）
- **来源**：`bootstrap_test.go` 1763 行、`followup_test.go` 641 行、`run_test.go` 631 行、`reencrypt_test.go` 620 行按历史任务堆积；拆分内部包后若不做测试分层与依赖门禁，后续仍可能重新膨胀或形成反向 import。
- **行为**：按包/职责拆分测试（facade 契约、runtime 生命周期、configcheck、routerwire、assemble、bootflow、cli、reencrypt），保留所有行为断言与 mocks；删除迁移后遗留的重复 helper/死代码；增加依赖图自动化断言：所有 `bootstrap/internal/*` 禁止 import public `bootstrap`，`bootstrap` facade 不承载装配/CLI/校验实现，`bootstrap` 单文件/单函数规模达到文档门禁；更新 `docs/architecture/bootstrap.md`、`core-architecture.md`、`framework-overview.md` 的目录/度量/完成状态；`scripts/measure-bootstrap.sh`（或专门脚本）记录拆分前后行数、包依赖、二进制变化。
- **候选文件**：`bootstrap/**/*_test.go`（拆分后各包测试）、`bootstrap/**/deps_test.go`、`docs/architecture/bootstrap.md`、`docs/architecture/core-architecture.md`、`docs/architecture/framework-overview.md`、`scripts/measure-bootstrap.sh`、`docs/project/tasks.md`、`docs/README.md`
- **依赖**：T106
- **验收线**：`go test ./... -count=1`、`go test -race ./... -count=1`、`go vet ./...` 全绿；`go build ./...` 与 `go build -tags axon_core ./...` 通过；`go test ./bootstrap/...` 全绿；内部包反向 import 检查通过；默认/最小生成项目 `go mod tidy && go build ./... && go test ./...` 通过；拆分行数/依赖度量记录入文档，无公共 API 破坏。
- **回归测试**：公共 facade 编译与行为契约、各内部包单元测试、依赖 DAG 断言、生成项目默认/最小构建、全量 race、CLI/reencrypt 行为回归；**状态**:已实现

---

## 阶段 10 · 全仓包边界与代码体量治理规划（T108–T122）

> 设计依据：[package-boundaries.md](../architecture/package-boundaries.md)。目标是在保持公开 import 路径、生成项目模板、build tag 矩阵与全部行为语义不变的前提下，按领域拆出低耦合内部实现包/叶子 contract 包，解决大包、大文件和长函数问题，避免机械按行数拆公开包。每项任务独立提交，先补回归/编译基线，再迁移实现，完成依赖方向与规模门禁。

### 优先级总览

| 任务 | 等级 | 目标包/边界 | 主题 | 依赖 |
|---|---|---|---|---|
| T108 | **P2** | 全仓度量/门禁 | `scripts/measure-packages.sh`、包边界文档与复杂度/依赖门禁基线 | 无 |
| T109 | **P2** | `config` | public facade + `config/types` + 内部 defaults/sections/load 拆分 | T108 |
| T110 | **P2** | `apidoc` | `internal/schema` + `internal/openapi` 拆分，公开 API 不变 | T108 |
| T111 | **P2/P3** | `view` | `render.go` 模板加载/FuncMap/构造阶段化 | T108 |
| T112 | **P3** | `scaffold` | 生成计划/模板渲染/元数据/事务写入阶段化 | T108 |
| T113 | **P3** | `bootstrap/internal/reencrypt` | `runReencrypt`/rollback 阶段化，保持 T95/T100 WAL 语义 | T108 |
| T114 | **P2/P3** | `database` | migration 子系统内部化 + pagination 文件拆分，Migrator facade 保持 | T108 |
| T115 | **P2/P3** | `filesystem` | `internal/cloudupload` 抽离上传计划/校验/分片引擎 | T108 |
| T116 | **P3** | `filesystem` drivers | `filesystem/driver` contract + 可选云驱动子包，保留 build tag 矩阵 | T115 |
| T117 | **P2/P3** | `queue` core | `queue/contract` 叶子契约 + retry/核心驱动内部文件拆分 | T108 |
| T118 | **P3** | `queue` drivers | RocketMQ/RabbitMQ/NSQ driver 子包化与细粒度标签注册 | T117 |
| T119 | **P3** | `mail` | `mail/driver` contract + 可选云驱动子包，保留 log/smtp 核心 | T108 |
| T120 | **P3** | `sms` | `sms/driver` contract + 可选云驱动子包，保留 log 核心 | T108 |
| T121 | **P3** | `cache` | 保持公开 facade，拆分 backend/选项/辅助实现文件与内部包 | T108 |
| T122 | **P3** | `router` | 保持公开 facade，抽离 pathmatch/metadata 内部 helper 与文件拆分 | T108 |

### T108 包边界度量、门禁与基线（P2）
- **来源**：T107 后 `bootstrap` 已有度量与门禁，但全仓仍有 54 个 package；`queue`/`filesystem`/`config`/`database`/`cache` 等体量与高 fan-in/fan-out 没有统一基线，后续拆分容易失去目标或破坏依赖方向。
- **行为**：新增 `scripts/measure-packages.sh`，输出每个 package 生产/测试行数与文件数、大文件/大函数 Top N、内部 package fan-in/fan-out、关键依赖；新增/完善包边界架构测试，断言内部包不反向 import 公开 facade、公开 facade 不直接依赖禁止的能力实现；固化 `docs/architecture/package-boundaries.md` 的分阶段顺序与验收门槛；记录拆分前基线。
- **候选文件**：`scripts/measure-packages.sh`（或扩展 `scripts/measure-minimal.sh`）、`docs/architecture/package-boundaries.md`、`docs/architecture/framework-overview.md`、`docs/project/tasks.md`、`*_deps_test.go`（按包族新增）
- **依赖**：无
- **验收线**：脚本可重复运行并产出基线；`go test ./... -count=1` 通过；门禁测试在现有仓库全绿，并能感知新增反向 import/超限函数；文档记录当前 package/文件/函数/依赖基线。
- **回归测试**：度量脚本输出、依赖方向断言、公开 API 编译基线、既有 `bootstrap/deps_test.go` 门禁不回归；**状态**:已实现

### T109 `config` public facade 与 types/defaults/sections 拆分（P2）
- **来源**：`config` 21 文件/2603 行，fan-in 28 为全仓最高；`defaults.go` 的 `defaults` 单函数 230 行，section loader/store 约 435 行；直接拆公开包会破坏大量调用方。
- **行为**：保持 `config` 公开 import 路径与 `config.Config`/各段类型/`Load`/`Env` 等 API 兼容；按 `bootstrap/options` 模式评估并落地 `config/types`（公开 leaf）+ `type` 别名兼容；将 defaults 按配置域拆成内部 helper；将 section snapshot/merge/loader/store 与 load 流程放入 `config/internal/*`；保留 `.env` 精确恢复、override、校验与默认值顺序。
- **候选文件**：`config/{config.go,defaults.go,env.go,section*.go,*.go}`、`config/types/*`、`config/internal/{defaults,sections,load}/*`、`config/*_test.go`、`docs/architecture/config-system.md`
- **依赖**：T108
- **验收线**：`go test ./config ./... -count=1` 与 `go test -race ./config ./... -count=1` 全绿；外部 `config.Config{...}`/`config.Load`/段类型编译兼容；`defaults` 长函数拆分达到门禁；section 合并/环境变量/文件覆盖/默认值测试不回归。
- **回归测试**：全配置段默认值、TOML/环境变量/`.env` 精确恢复、`ConfigSections` 合并顺序、section store 临时/持久覆盖、非法配置错误文本、公开类型别名编译；**状态**:已实现

### T110 `apidoc` schema/openapi 内部边界拆分（P2）
- **来源**：`apidoc` 3 文件 1182 行，`schema.go` 650 行、`openapi.go` 483 行；reflection schema 与 OpenAPI 文档生成耦合在少量大文件中。
- **行为**：保持 `apidoc` 公开 API 不变；拆出 `apidoc/internal/schema`（反射模型/字段/类型映射/循环引用处理）与 `apidoc/internal/openapi`（Operation/Parameter/Response/JSON 结构生成）；顶部 `apidoc` 仅保留 facade 和兼容导出；拆分 `operation` 长函数。
- **候选文件**：`apidoc/{apidoc.go,schema.go,openapi.go,*_test.go}`、`apidoc/internal/{schema,openapi}/*`、`router` 元数据消费测试、`docs/architecture/api-docs.md`
- **依赖**：T108
- **验收线**：`go test ./apidoc ./router ./bootstrap -count=1` 与 `-race` 全绿；生成 OpenAPI JSON 字段/顺序/DTO/递归类型/错误行为不回归；公开 API 与 `docs:generate` 输出兼容。
- **回归测试**：struct/指针/切片/map/time/自定义类型 schema、循环引用、Operation/参数/响应生成、API docs 生产禁用、`docs:generate` CLI 输出；**状态**:已实现

### T111 `view` 模板加载与渲染构造阶段化（P2/P3）
- **来源**：`view/render.go` 426 行，`New` 单函数约 190 行；目录校验、模板加载、FuncMap 注册、Renderer 构造混在一起。
- **行为**：保持 `view.Renderer`/`New`/`Render` 公开 API 不变；拆为 `loader.go`、`funcs.go`、`render.go` 或内部 helper；保留模板缺失/语法错误/目录不存在错误语义与并发渲染行为。
- **候选文件**：`view/{render.go,*_test.go}`、`view/{loader.go,funcs.go}`、`docs/architecture/view.md`
- **依赖**：T108
- **验收线**：`go test ./view ./bootstrap -count=1` 与 `-race` 全绿；`New` 函数达到规模门禁；模板/布局/函数/静态渲染/错误路径行为不回归。
- **回归测试**：模板加载与布局、FuncMap、并发 Render、缺失目录/非法模板、生成项目 view 构建；**状态**:已实现

### T112 `scaffold` 生成流程阶段化（P3）
- **来源**：`scaffold/scaffold.go` 473 行，`generateWithTemplate` 约 131 行；目录规划、模板遍历、写入、元数据和事务回滚交织。
- **行为**：保持 `Generate`/`GenerateMinimal`/模板与元数据格式兼容；拆为计划、模板渲染/重命名、元数据、原子写入/回滚 helper；保留拒绝覆盖非空目录、临时目录生成后原子移动、模板版本 metadata 语义。
- **候选文件**：`scaffold/{scaffold.go,*_test.go}`、`scaffold/{plan.go,render.go,metadata.go}`、`docs/architecture/scaffold.md`
- **依赖**：T108
- **验收线**：`go test ./scaffold -count=1` 与 `-race` 全绿；默认/最小模板生成、构建、CLI `axon new --minimal`、拒绝覆盖/回滚行为不回归；`generateWithTemplate` 达到规模门禁。
- **回归测试**：默认/最小模板文件与 metadata、非空目录拒绝、生成失败清理、`make` 生成回归、生成项目 build/test；**状态**:已实现

### T113 `bootstrap/internal/reencrypt` engine/rollback 阶段化（P3）
- **来源**：`runReencrypt` 约 201 行仍混合扫描、pending 计算、事务 journal 写、DB 更新与汇总；`runReencryptRollback` 虽已抽出 reader 但仍较长。
- **行为**：保持 `crypt:reencrypt` CLI/JSONL/T95 pre-commit fsync/T100 尾部恢复/rollback 校验/production `--force` 全部语义；将 `runReencrypt` 拆为 batch scan、pending build、journal transaction、result/summary 阶段；将 rollback 批处理和错误汇总拆为小函数；不改变错误文本和注入 seam。
- **候选文件**：`bootstrap/internal/reencrypt/{engine.go,journal.go,rollback.go,command.go,*_test.go}`、`docs/manual/crypt.md`、`docs/architecture/crypt.md`
- **依赖**：T108
- **验收线**：`go test ./bootstrap/internal/reencrypt ./crypt -count=1` 与 `-race` 全绿；`runReencrypt` 达到规模门禁；T95/T100 崩溃、尾部恢复、幂等、续跑、生产 guard 回归全通过。
- **回归测试**：dry-run/幂等/续跑、pre-commit journal 写入失败/事务失败截断、尾部半行修复、中间损坏拒绝、rollback 字段/重复/顺序、production `--force`；**状态**:已实现

### T114 `database` migration 内部化与分页文件拆分（P2/P3）
- **来源**：`database` 2024 行/11 文件；`migrate.go` 412 行承载 goose provider/dialect/lock/迁移流程，`pagination.go` 529 行混合 offset/cursor 与 Repository helper。
- **行为**：`database.Manager`/`Scope`/`Repository`/`Migrator` 公开 API 保持不变；将 goose 供给、dialect、session locker、迁移状态/回滚流程迁入 `database/internal/migrate`，公开 `Migrator` 委托；拆分 `pagination.go` 为 cursor/offset/helper 文件并保持泛型与 SQL 行为；不改变 AutoMigrate/Scope/生产拒绝语义。
- **候选文件**：`database/{migrate.go,pagination.go,repository.go,manager.go,*_test.go}`、`database/internal/migrate/*`、`docs/architecture/database.md`
- **依赖**：T108
- **验收线**：`go test ./database ./bootstrap ./bootstrap/internal/cli -count=1` 与 `-race` 全绿；Migrator 公开 API/错误/迁移锁定行为不回归；cursor/offset 分页与事务 propagation 测试全通过；内部包不反向 import database facade。
- **回归测试**：migrate up/down/status/fresh、mysql locker 限制、生产 AutoMigrate、Scope/AutoMigrate、cursor/keyset/offset 分页、事务传播、CLI migrate；**状态**:已实现

### T115 `filesystem` cloud upload engine 内部化（P2/P3）
- **来源**：`filesystem` 2761 行/17 文件，`helpers.go` 503 行集中 prepareCloudPut/uploadReader/分片重试/Abort/checksum/ACL/SSE 计划；local/云 driver 与公共 Storage facade 混在同一包。
- **行为**：保持 `filesystem.Storage`/`Options`/`With*`/`Driver`/`Filesystem` 公开 API 与能力矩阵；将云上传计划、校验 reader、multipart 执行、错误/大小/校验和/取消语义迁入 `filesystem/internal/cloudupload`（或等价内部包）；`filesystem` 公开实现只做适配；保持 local/memory/S3/OSS/COS/OBS/Kodo 行为与 T90/T97 测试不回归。
- **候选文件**：`filesystem/{filesystem.go,storage.go,helpers.go,local.go,memory.go,*_test.go}`、`filesystem/internal/cloudupload/*`、`docs/architecture/storage.md`、`docs/manual/storage.md`
- **依赖**：T108
- **验收线**：`go test ./filesystem ./bootstrap -count=1` 与 `-race` 全绿；云上传 mock/真实集成、16 MiB 分片、未知长度流式、checksum/size/cancel/Abort/ACL/SSE 回归全通过；filesystem 公开 API 无破坏。
- **回归测试**：local/memory、s3/oss/cos/obs/kodo 能力矩阵、multipart 重试/Abort/checksum mismatch、Kodo ResumeUploader、OBS SSE 拒绝、云凭据 skip、文件 root-safe；**状态**:已实现

### T116 `filesystem` driver contract 与可选驱动子包（P3）
- **来源**：T99 已用细粒度 build tag 隔离可选云驱动，但 5 个云驱动仍在 filesystem 包内并依赖包内 helpers；T115 抽离上传引擎后具备真正子包化条件。
- **行为**：评估并抽离公开 `filesystem/driver` 叶子 contract（Driver/Storage/Options 类型兼容 alias），将 s3/oss/cos/obs/kodo 驱动移至可独立 import 的 driver 子包或注册包；保留 `axon_core`/`axon_s3`/`axon_no_*` build tag 矩阵与默认完整自动注册；`filesystem.S3Driver()` 等显式注册入口兼容；禁止 driver 反向 import public filesystem。
- **候选文件**：`filesystem/*.go`、`filesystem/driver/*`、`filesystem/drivers/*`、`filesystem/*_test.go`、`scripts/verify-driver-tags.sh`、`docs/manual/storage.md`、`docs/architecture/framework-overview.md`
- **依赖**：T115
- **验收线**：`go test ./filesystem/... ./bootstrap -count=1`、`go test -tags axon_core ./filesystem -count=1`、`scripts/verify-driver-tags.sh` 全绿；默认完整与 selected/no driver 构建均通过；显式构造器/`Options.FilesystemDrivers` 与真实云 skip 行为不回归。
- **回归测试**:云驱动构造/能力矩阵、build tag 组合、driver 注册/覆盖、upload/Abort/checksum、真实云集成 skip 与默认行为;**状态**:已实现

### T117 `queue` contract 与核心包内部拆分（P2/P3）
- **来源**：`queue` 2829 行/15 文件，公共 Queue/Message/Options/Driver 类型、核心 redis/database/sync/memory 驱动、retry 与外部队列驱动混在一起；`rabbitmq.go` 619、`database.go` 504、`redis.go` 492 行。
- **行为**：保持公开 `queue` API 与 custom driver 注入、Queue/Probe/Retry/DLQ 语义；抽离 `queue/contract`（或等价公开叶子）承载共享接口/消息/选项类型并通过 alias 兼容；将 retry/延迟/DLQ helper、核心驱动按职责拆文件/内部包；保持 `axon_core` 与可选驱动 build tag 注册机制。
- **候选文件**：`queue/{queue.go,drivers.go,retry.go,redis.go,database.go,sync.go,memory.go,*_test.go}`、`queue/contract/*`、`docs/architecture/queue.md`
- **依赖**：T108
- **验收线**：`go test ./queue ./bootstrap -count=1` 与 `-race` 全绿；核心 redis/database/sync 行为、retry/DLQ/延迟/lease/Probe 语义不回归；public facade/alias 编译兼容；核心文件达到门禁。
- **回归测试**:Redis Streams、database lease/retry/DLQ、sync、message envelope、Publish/Consume options、Ping/Close/context、生产校验、T96 probe;**状态**:已实现

### T118 `queue` 可选外部队列驱动子包化（P3）
- **来源**：T99 的细粒度 build tag 仍将 RocketMQ/RabbitMQ/NSQ 实现放在 queue 包；T90 真实验收已覆盖本地 broker，但 driver 体量与 SDK 依赖应彻底可选。
- **行为**：将 rocketmq/rabbitmq/nsq 驱动迁入独立可 import 子包/注册包（保留细粒度 build tag 与默认自动注册）；通过 `queue/contract` 实现 Driver；保留 `queue.RocketMQDriver()` 等显式注册入口、T90 真实集成测试、T96 RocketMQ `probe_mode=unverified|nameserver` 与 NSQ 多 nsqd Probe；禁止 driver 反向 import public queue。
- **候选文件**：`queue/{rocketmq.go,rabbitmq.go,nsq.go,rocketmq_probe.go,*_test.go}`、`queue/drivers/*`、`queue/contract/*`、`scripts/verify-driver-tags.sh`、`docs/architecture/queue.md`、`docs/manual/queue.md`
- **依赖**：T117
- **验收线**：`go test ./queue/... ./bootstrap -count=1`、`go test -tags axon_core ./queue -count=1`、`scripts/verify-driver-tags.sh` 全绿；真实 broker 脚本或可运行环境回归不回归；driver 子包无反向依赖；默认 full build 自动注册，core/selected/exclude tags 正确。
- **回归测试**:RocketMQ/NSQ/RabbitMQ 单测与集成、Probe 策略、重试/DLQ/headers/批量/优雅关闭、build tag 组合、显式构造器注入、无 broker skip;**状态**:已实现

### T119 `mail` 可选云驱动 contract 与子包化（P3）
- **来源**：`mail` 857 行/10 文件，aliyun/tencent/sendcloud 云驱动与核心 smtp/log 混在同一包，虽已有 build tag 但 SDK 依赖/文件边界可进一步独立。
- **行为**：保持公开 `mail.Mailer`/`Message`/`Driver`/`New`/`CheckProduction` 兼容；评估叶子 contract + 可选 driver 子包（或注册包），将 aliyun/tencent/sendcloud 迁出公开核心包；保留细粒度 build tag、显式构造器、生产 log 拒绝与凭据校验语义；禁止 driver 反向 import public mail。
- **候选文件**：`mail/{mail.go,drivers*.go,aliyun.go,tencent.go,sendcloud.go,*_test.go}`、`mail/driver/*`、`mail/drivers/*`、`docs/architecture/mail.md`、`docs/manual/mail.md`
- **依赖**：T108
- **验收线**：`go test ./mail ./bootstrap -count=1` 与 `-race` 全绿；`go test -tags axon_core ./mail`、full/selected/no-driver 构建通过；log/smtp 与云 driver 行为、生产校验、build tag 注册不回归。
- **回归测试**:smtp/log/云 driver 构造与发送 mock、凭据/收件人校验、生产保护、build tag 矩阵、默认注册与显式注入;**状态**:已实现

### T120 `sms` 可选云驱动 contract 与子包化（P3）
- **来源**：`sms` 763 行/9 文件，aliyun/tencent/huawei 云驱动与核心 log 混在同一包，已有 build tag 但可进一步拆出可选 SDK。
- **行为**：保持公开 `sms.Sender`/`SendRequest`/`SendResult`/`Driver`/`New`/`CheckProduction` 兼容；评估叶子 contract + 可选 driver 子包/注册包，将 aliyun/tencent/huawei 迁出公开核心包；保留细粒度 build tag、显式构造器、生产 log 拒绝与参数校验；禁止 driver 反向 import public sms。
- **候选文件**：`sms/{sms.go,drivers*.go,aliyun.go,tencent.go,huawei.go,*_test.go}`、`sms/driver/*`、`sms/drivers/*`、`docs/architecture/sms.md`、`docs/manual/sms.md`
- **依赖**：T108
- **验收线**：`go test ./sms ./bootstrap -count=1` 与 `-race` 全绿；`go test -tags axon_core ./sms`、full/selected/no-driver 构建通过；log 核心与云 driver、生产校验、build tag 注册不回归。
- **回归测试**:log/云 driver 构造与发送 mock、Params/ParamsMap 校验、凭据/生产保护、build tag 矩阵、默认注册与显式注入;**状态**:已实现

### T121 `cache` 高 fan-in facade 内部实现整理（P3）
- **来源**：`cache` 1841 行/8 文件，约 96 个导出函数；高 fan-in(11) 且 `cache/database.go` 460 行、多种 backend/选项/fetch 语义集中在公开包中。
- **行为**：保持 `cache.CacheInterface`/`ErrorAwareCache`/`Fetch`/GETDEL/AtomicLockStore/DistributedLockStore 等公开 API 与各 backend 行为不变；不拆公开 package/import 路径；将内部编码、backend 共享 helper、选项校验/legacy adapter、database backend 内部实现按职责拆文件或 `cache/internal/*`；保留 legacy cache adapter、corrupt payload、unavailable/error 语义和分布式锁能力。
- **候选文件**：`cache/{cache.go,compat.go,memory.go,redis.go,database.go,ristretto.go,atomic.go,*_test.go}`、`cache/internal/*`、`docs/architecture/cache.md`
- **依赖**：T108
- **验收线**：`go test ./cache ./database ./lock ./bootstrap -count=1` 与 `-race` 全绿；全部 cache backend/legacy adapter/ErrorAware/Fetch/GETDEL/DistributedLockStore 测试不回归；无公开 import 变更。
- **回归测试**:memory/redis/database/ristretto CRUD/TTL/GETDEL、Fetch/FetchAndDelete/ErrorAware、legacy adapter、corrupt/unavailable、AtomicLock/DistributedLock、生产锁检测;**状态**:已实现

### T122 `router` 高 fan-in facade 内部 helper 整理（P3）
- **来源**：`router` 1600 行/13 文件，约 92 个导出函数；`router.go` 608 行，高 fan-in(7) 且被 routerwire/middleware/apidoc 广泛依赖。
- **行为**：保持 `Router`/`Context`/`RouteInfo`/`Route`/`Auth`/`Middleware`/`Handler` 等公开 API、路由材料化顺序、group/middleware/name/conflict 错误语义不变；不拆公开 package/import 路径；将路径匹配/参数解析/路由元数据纯 helper 与内部文件拆分到 `router/internal/*` 或包内文件；保留 Raw+Auth 拒绝、WebSocket/service injector、TrailingSlash、trusted proxies 等行为。
- **候选文件**：`router/{router.go,route.go,context.go,group.go,handlers.go,*_test.go}`、`router/internal/{pathmatch,metadata}/*`、`docs/architecture/core-architecture.md`
- **依赖**：T108
- **验收线**：`go test ./router ./bootstrap ./bootstrap/internal/routerwire ./middleware ./apidoc -count=1` 与 `-race` 全绿；路由注册/分组/参数/命名/冲突/Raw+Auth/health/docs 测试全通过；公开 API 无破坏。
- **回归测试**:路由树匹配/参数/优先级、group/middleware 顺序、命名路由/权限元数据、Raw+Auth/409/冲突、service injector、healthz/readyz/api docs、静态 handler 交互;**状态**:已实现

> 后续观察清单（完成 T108-T122 后按度量结果决定是否单列 T123+）：`cron/lease/session/notification/httpclient/websocket` 包内文件拆分；`util/convert.go` 与根包 `app_*.go` 文件整理；大测试文件（`session_test.go`、`httpclient/client_test.go`、`notification/notification_test.go`、`tracing/tracing_test.go`、`queue/integration_test.go`）按行为域拆分；每个任务继续单个模块一提交，禁止为文件行数机械拆公开包。

---

## 阶段 11 · 两轮审查整改实施计划（T123–T138）

> 设计依据：2026-12-17 第一轮架构审查报告与第二轮源码真实性审查报告（C-01～C-15、D-01～D-05）。本阶段**只做加固与缺陷修复**：不改变公开 API/import 路径，不引入 DI 容器、全局注册框架或新业务能力；每个任务只处理一个模块/一个主题，按依赖顺序单提交。

### 分类总览

| 任务 | 等级 | 分类 | 修改主题 | 依赖 |
|---|---|---|---|---|
| T123 | **P1** | **必须修复** | `auth` JWT refresh 用户锁 lease 化、有界 context、保留命名空间 | T69、T70、T79 |
| T124 | **P1** | **必须修复** | `websocket` Redis bus 订阅失败/断线重连与关闭收敛 | T7 |
| T125 | **P1** | **必须修复** | `bootstrap/internal/configcheck` 生产安全配置硬校验（CSRF/skip_verify/safe_methods） | T8、T26、T31 |
| T126 | **P1** | **必须修复** | `session` cache 操作请求 context/超时传播，保持 fail-closed | T25、T69、T70、T79 |
| T127 | **P1** | **必须修复** | `queue` Consumer 关闭生命周期（Close 取消活跃 Consume） | T117、T118 |
| T128 | **P1** | **必须修复** | 生产环境 process-local cache 启动策略收紧 | T3、T108 |
| T129 | **P2** | **建议修复** | `Application.OnClose` 关闭后/并发注册 hook 安全 | T1、T8、T107 |
| T130 | **P2** | **建议修复** | `config` Section Store Close 等待 watcher/notify drain | T109 |
| T131 | **P2** | **建议修复** | `database` cursor token 绑定过滤条件签名 | T114 |
| T132 | **P2** | **建议修复** | `httpclient` retry `io.Reader` body 有界缓冲 | T31 |
| T133 | **P2** | **建议修复** | `notification` 并发消费原子 dedup claim | T23、T78、T79 |
| T134 | **P2** | **建议修复** | `cron` Stop 对不合作 job 的有界关闭 | T18、T69 |
| T135 | **P2** | **建议修复** | `event` WorkerPool/Dispatcher Close 有界关闭 | T15、T107 |
| T136 | **P2** | **建议修复** | `scaffold` 模板移除 init 全局注册依赖，改用 Application-scoped 注册 | T9、T67、T112 |
| T137 | **P2** | **建议修复** | `auth` RBAC provider 超时后的并行/生命周期保护，避免 goroutine 泄漏 | T77、T79 |
| T138 | **P2** | **建议修复** | `bootstrap/internal/cli` 强制 drain 超时后 shutdown 语义与可观测性 | T8、T107 |

> 不在本阶段立项的审查项见文末「暂缓 / 不修改清单」；禁止把该清单中的未来能力混入上述任务。

### T123 `auth` JWT refresh 用户锁 lease 化与保留命名空间（必须修复 · P1）
- **来源**：第二轮审查 C-02、D-03；第一轮 P1-02。
- **行为**：保持 `Sign`/`Refresh`/`Revoke`/`RevokeAll` 公开签名、token 格式、轮换/重用检测与错误语义不变；将 `withUserLock` 的裸 `SetNX(10s)` 改为复用 `lease.Lease`/`lease.Heartbeat`：有界 acquire/renew/release、owner 校验、lost 检测、TTL 级失权；锁 key 使用 cache 保留命名空间 `cache.KeyPrefixRefresh + "lock:"`，使 `cache.Clear` 不会删除在途锁；auth cache 操作使用有界 context，不接受无超时 `context.Background()` 长期阻塞。不改变 access token 语义。
- **文件**：`auth/jwt.go`、`auth/auth_test.go`、`auth/regression_test.go`、新增 `auth/refresh_lock_test.go`、`docs/architecture/auth.md`、`docs/manual/auth.md`
- **依赖**：T69、T70、T79
- **验收线**：`go test ./auth ./cache -count=1` 与 `-race` 全绿；慢/失联 `AtomicLockStore` 下并发 Refresh + RevokeAll 不产生激活 refresh token；持有 refresh lock 时 `cache.Clear` 保留 lock；公开 API 编译与现有 refresh/reuse 测试不回归。
- **回归测试**：并发 Sign/Refresh/RevokeAll、慢 cache/lock 超时、renew 失权、`cache.Clear` 保留 refresh lock、现有 token 轮换/重放/错误文本。**状态**:已实现

### T124 `websocket` Redis bus 订阅失败与断线重连可靠性（必须修复 · P1）
- **来源**：第二轮审查 C-01；第一轮 P1-04。
- **行为**：保持 `Manager`/`Bus` 公开 API 与本地投递、Publish 超时、Close 超时不变；Redis bus 订阅失败不再静默当作正常连接：运行时记录 degraded 状态并通过退避重连重新订阅；pub/sub channel 关闭或连接错误后自动恢复，避免跨实例广播永久停止；Close 必须取消重连/接收 goroutine 并有界返回，不引入新消息协议。
- **文件**：`websocket/bus.go`、`websocket/manager.go`、`websocket/websocket_test.go`、`websocket/review_regression_test.go`、新增 `websocket/bus_reconnect_test.go`、`docs/architecture/websocket.md`、`docs/manual/websocket.md`
- **依赖**：T7
- **验收线**：`go test ./websocket ./bootstrap -count=1` 与 `-race` 全绿；fake/miniredis 模拟订阅失败、channel 关闭、Redis 恢复后重订阅成功；双 Manager 跨实例广播回归通过；Close 后无重连 goroutine 残留。
- **回归测试**：现有 pub/sub、频道隔离、Publish/Close 有界测试；订阅失败与重连；断线期间本地投递不受影响；Close 竞态与 goroutine 检查。**状态**:已实现

### T125 `configcheck` 生产安全配置硬校验（必须修复 · P1）
- **来源**：第二轮审查 C-03；第一轮 P1-03、P1-07。
- **行为**：仅收紧生产启动安全校验，不新增配置字段：production 下拒绝 `csrf.enabled=false`、拒绝 `csrf.safe_methods` 包含非 `GET/HEAD/OPTIONS/TRACE` 的方法、拒绝 `http_client.skip_verify=true`；local/dev 行为保持不变；错误信息明确指出配置键与修复方式。现有 `session.secure`/`cookie.secure`/CORS wildcard+credentials/API docs 校验保持。
- **文件**：`bootstrap/internal/configcheck/validate.go`、新增 `bootstrap/internal/configcheck/validate_test.go`、`bootstrap/bootstrap_production_test.go`、`docs/manual/configuration.md`、`docs/manual/httpclient.md`、`docs/architecture/session.md`
- **依赖**：T8、T26、T31
- **验收线**：`go test ./bootstrap ./bootstrap/internal/configcheck -count=1` 与 `-race` 全绿；production 配置矩阵逐项启动失败；local/dev 合法配置、现有安全配置测试不回归。
- **回归测试**：CSRF disabled、非法 safe_methods、skip_verify=true、session/cookie secure、CORS wildcard+credentials、API docs production 拒绝。**状态**:已实现

### T126 `session` cache 操作 context/超时传播（必须修复 · P1）
- **来源**：第二轮审查 C-04、D-01；第一轮 P1-05。
- **行为**：不改变 `session.Manager`/`Session` 公开方法签名、cookie/锁/合并/fail-closed 语义；`load`、`storeValues`、`delete` 及分布式锁 acquire/release 从请求/调用方 context 派生有界 context（内部操作超时常量，受调用方更短 deadline 约束），请求取消时停止等待；保留 `FromWithError`/`SyncCookie`/`Save` 在 cache unavailable 时 503、不伪造 session、不丢 pending、不提前写 cookie 的行为。同步修正文档中与实际 API 不一致的读取路径描述。
- **文件**：`session/manager.go`、`session/session.go`、`session/session_test.go`、`middleware/session.go`、`middleware/session_test.go`、`docs/architecture/session.md`
- **依赖**：T25、T69、T70、T79
- **验收线**：`go test ./session ./middleware ./bootstrap -count=1` 与 `-race` 全绿；慢 cache 下请求取消/超时在界限内返回；存储失败仍返回 503 且无 Set-Cookie；并发合并/Regenerate/锁失权测试不回归。
- **回归测试**：现有 Session 全部测试、请求 ctx 取消/慢 store、cache unavailable 路径、分布式锁超时、cookie 失败抑制、并发共享 Redis。**状态**:已实现

### T127 `queue` Consumer 关闭生命周期（必须修复 · P1）
- **来源**：第二轮审查 C-08；第一轮 P1-05。
- **行为**：不改变 `Queue`/`Driver`/`Contract` 公开 API 与消息语义；Redis/Database/Memory/Sync 及可选外部驱动在 `Consume` 启动时登记可取消的 consumer，`Close()` 取消自身活跃 consumer 并在有界等待内收敛；调用方传入的 ctx 语义保持（外部取消仍生效）；不把 handler 阻塞变成无限 Close 等待，不新增消费功能。
- **文件**：`queue/redis.go`、`queue/database.go`、`queue/database_worker.go`、`queue/memory.go`、`queue/sync.go`、`queue/internal/consumers/registry.go`、`queue/drivers/rabbitmq.go`、`queue/drivers/nsq.go`、`queue/drivers/rocketmq.go`、`queue/consumer_close_test.go`、`queue/redis_test.go`、`queue/database_test.go`、`queue/review_regression_test.go`、`queue/drivers/rabbitmq_test.go`、`queue/drivers/integration_test.go`、`docs/architecture/queue.md`、`docs/manual/queue.md`
- **依赖**：T117、T118
- **验收线**：`go test ./queue/... ./bootstrap -count=1` 与 `-race` 全绿；各核心驱动 `Close` 后 cooperative consumer 在界限内退出；`axon_core` queue 测试通过；既有 Redis/Database/Sync retry/DLQ/lease 测试不回归。
- **回归测试**：Close 时活跃 Consume 退出、并发 Consume/Close、外部 ctx 取消、Redis Streams、database lease/DLQ、memory/sync、可选驱动 build tag 测试。**状态**:已实现

### T128 生产环境 process-local cache 启动策略收紧（必须修复 · P1）
- **来源**：第二轮审查 C-15/P-01；第一轮 P1-06。
- **行为**：不新增配置键、不改变 local/dev 行为；production 下 `cache.driver=memory/ristretto` 不再仅告警而是启动失败，明确提示多实例共享 cache 要求；测试/开发继续使用 memory/ristretto；保留 Redis/database 分布式 cache 语义和 Cron 分布式锁现有检查；同步文档说明单机生产必须显式使用共享 cache 或未来 opt-in 任务。
- **文件**：`bootstrap/internal/assemble/database_redis.go`、`bootstrap/bootstrap_production_test.go`、`docs/manual/cache-redis-lock.md`、`docs/manual/configuration.md`
- **依赖**：T3、T108
- **验收线**：`go test ./bootstrap ./cache ./bootstrap/internal/assemble -count=1` 与 `-race` 全绿；production memory/ristretto 启动失败；local/dev 合法配置、生产 Redis/database cache 测试不回归。
- **回归测试**：production cache 配置矩阵、cron distributed-lock 校验、local memory cache、minimal profile、现有 production 安全启动测试。**状态**:已实现

### T129 `Application.OnClose` 关闭后/并发注册 hook 安全（建议修复 · P2）
- **来源**：第二轮审查 C-05；第一轮关闭生命周期风险。
- **行为**：关闭状态与 hook 注册在同一锁下判定；`Close` 后不再静默接受不会执行的 hook（按现有风格记录明确拒绝/错误日志，不改变 `OnClose` 公开签名）；并发 `Close`/`OnClose` 不允许 hook 遗留或执行两次；现有 hook LIFO、panic 隔离、重复 Close 幂等保持。
- **文件**：`app_lifecycle.go`、新增 `app_lifecycle_test.go`、`bootstrap/bootstrap_lifecycle_test.go`、`bootstrap/internal/runtime/registry.go`
- **依赖**：T1、T8、T107
- **验收线**：`go test . ./bootstrap -count=1` 与 `-race` 全绿；关闭后注册不被静默丢失；并发 Close/OnClose 全部 hook 恰好执行一次或不接受；panic hook 不阻断其余 hook。
- **回归测试**：LIFO、重复 Close、hook panic、关闭后注册、并发注册/关闭、现有 bootstrap lifecycle 隔离测试。**状态**:已实现

### T130 `config` Section Store Close 等待 watcher/notify drain（建议修复 · P2）
- **来源**：第二轮审查 C-07；第一轮 P2-01。
- **行为**：不改变 `Section`/`Store` 公开 API 与异步 watcher 顺序；`Store.Close` 设置 closed 后等待 notifyLoop 退出，并阻止已关闭 store 的新回调进入；Close 有界返回，避免阻塞在业务 watcher 长任务上（明确日志/边界）；`Lookup`/定时器/Set/Reset/Watch 既有语义保持。
- **文件**：`config/internal/sections/store.go`、`config/internal/sections/store_test.go`、`config/section_test.go`、`docs/architecture/config-system.md`
- **依赖**：T109
- **验收线**：`go test ./config/... -count=1` 与 `-race` 全绿；Close 后不再调用 watcher；并发 Set/Close 无残留 goroutine；Temp TTL、顺序、panic isolation 测试不回归。
- **回归测试**：慢 watcher + Close、并发 Set/Close、TTL 到期、watcher 顺序/取消/panic、Config.Close 重复调用。**状态**:已实现

### T131 `database` Cursor token 绑定过滤条件签名（建议修复 · P2）
- **来源**：第二轮审查 D-02；第一轮 P2-05。
- **行为**：不改变 `CursorQuery`/`ListCursor` 签名与 SQL 结果语义；在 cursor token 中加入规范化过滤条件签名（至少 `Where`、`Like`、`WithTrashed`，并明确 `Preload` 是否参与），下一页校验不一致返回明确 invalid cursor 错误；保留 order signature、版本、大小限制、非法 token 校验；兼容策略明确（旧 token 可拒绝或按版本迁移，不静默接受错误过滤）。
- **文件**：`database/pagination_cursor.go`、`database/pagination_helpers.go`、`database/pagination_test.go`、`docs/architecture/database.md`、`docs/manual/database.md`
- **依赖**：T114
- **验收线**：`go test ./database ./bootstrap -count=1` 与 `-race` 全绿；相同过滤分页结果不变；修改 Where/Like 携带旧 cursor 被拒绝；现有 cursor/SQL/事务测试不回归。
- **回归测试**：Where/Like 变更拒绝、相同过滤继续分页、order signature、非法 cursor、NULL 排序、非 UTC time、事务 propagation。**状态**:已实现

### T132 `httpclient` retry `io.Reader` body 有界缓冲（建议修复 · P2）
- **来源**：第二轮审查 C-10；第一轮 P2-06。
- **行为**：不新增公开配置字段、不改变默认 retry 次数和响应体限制；retry 需要重放 reader body 时只缓冲有界大小（内部常量上限）；超过上限时明确禁用该请求 retry 或返回清晰错误，不得无界 `io.ReadAll`；retry 关闭时保持流式 body 不复制；保留超时、重定向、SafeURL、日志脱敏行为。
- **文件**：`httpclient/client.go`、`httpclient/client_test.go`、`httpclient/regression_test.go`、`docs/manual/httpclient.md`
- **依赖**：T31
- **验收线**：`go test ./httpclient -count=1` 与 `-race` 全绿；小 reader retry 正常重放；超限大 reader 不会线性占用内存；无 retry 流式行为、SafeURL/重定向测试不回归。
- **回归测试**：小 body retry、超限 body 拒绝/禁用重试、无 retry streaming、响应体上限、重定向敏感头、SafeURL。**状态**:已实现

### T133 `notification` 并发消费原子 dedup claim（建议修复 · P2）
- **来源**：第二轮审查 C-11；第一轮 P2-09。
- **行为**：保持 `Notification`/`Notifier` 公开 API、通道发送顺序、失败重试与至少一次语义；对每个 `(notificationID, channel)` 使用 cache 原子 claim（优先 `AtomicLockStore`/SetNX，按现有 cache 能力降级）；已 claim 成功的 channel 不重复发送；发送失败释放 claim 或保持现有可重试语义并明确失败窗口；cache 不可用时保持 best-effort 不丢通知并记录告警，不新增业务通道。
- **文件**：`notification/notification.go`、`notification/notification_test.go`、新增 `notification/dedup_test.go`、`docs/architecture/notification.md`、`docs/manual/notification.md`
- **依赖**：T23、T78、T79
- **验收线**：`go test ./notification ./bootstrap -count=1` 与 `-race` 全绿；两 goroutine 并发 `Handle` 同 ID 时外部 sender 至多发送一次/符合明确重试策略；失败通道可重试；无 dedup 配置和 cache outage 行为不回归。
- **回归测试**：并发重复投递、部分通道失败重试、marker 写失败、cache unavailable、header 幂等、现有通知多通道测试。**状态**:已实现

### T134 `cron` Stop 对不合作 job 的有界关闭（建议修复 · P2）
- **来源**：第二轮审查 C-09；第一轮 P2-08。
- **行为**：不改变 `Scheduler.Stop` 公开签名与 lease 释放/跨周期 leader 语义；在 cooperative job 场景继续等待并完整释放租约；为等待增加内部有界关闭策略：超时后停止等待、记录仍在运行的 job/generation 信息，不提前释放仍可能执行中的 leader lease（按安全优先）；同步文档明确 job 必须尊重 ctx。
- **文件**：`cron/scheduler.go`、`cron/scheduler_test.go`、`cron/review_scheduler_test.go`、`docs/architecture/cron.md`、`docs/manual/cron.md`
- **依赖**：T18、T69
- **验收线**：`go test ./cron ./bootstrap -count=1` 与 `-race` 全绿；cooperative job 正常 drain；阻塞 job 下 Stop 不永久挂住且有明确超时日志；并发 Stop/Start、lease 释放、self-stop 测试不回归。
- **回归测试**：慢/阻塞 job、并发 Stop、Start-during-Stop、lease lost、renew failure、self-stop、TTL=0 本地互斥。**状态**:已实现

### T135 `event` WorkerPool/Dispatcher Close 有界关闭（建议修复 · P2）
- **来源**：第二轮审查 C-09；第一轮 P2-10/P3-05。
- **行为**：不改变 `Dispatcher`/`Event`/`Handler` 公开 API；对 async WorkerPool 增加有界关闭等待：cooperative handler 继续排空已提交任务；阻塞 handler 不使应用关闭永久挂住，超时后记录未完成任务并在安全边界返回；同步 Emit 语义、panic recovery、错误回调保持；不改变事件队列桥接协议。
- **文件**：`event/workerpool.go`、`event/dispatcher.go`、`event/event_test.go`、`event/regression_test.go`、`event/review_regression_test.go`、`docs/architecture/event.md`、`docs/manual/event.md`
- **依赖**：T15、T107
- **验收线**：`go test ./event ./bootstrap -count=1` 与 `-race` 全绿；正常 buffered jobs 完成；阻塞 handler Close 在界限内返回并记录告警；panic/队列饱和/重试语义不回归。
- **回归测试**：WorkerPool 懒启动/饱和/EmitAsync/Close、阻塞 handler 超时、queue bridge、handler panic、关闭后 Submit 拒绝。**状态**:已实现

### T136 `scaffold` 模板移除 init 全局注册依赖（建议修复 · P2）
- **来源**：第二轮审查 C-15；第一轮 P2-03。
- **行为**：保持生成项目行为、默认/minimal 模板、`.axon.json` metadata、`make` 与 CLI 命令不变；生成项目 `app/providers.go` 不再通过 blank import `database/factories`、`internal/policies` 触发全局 `init()`；模板改为显式通过 `Application` 的 scoped policy/factory/seeder 注册 API 装配；`AppServiceProvider` 不再写包级 `appseeders.DB`，改为 Application-scoped 注入；不新增业务示例功能。
- **文件**：`scaffold/templates/app/providers.go.tmpl`、`scaffold/templates/app/provider_app.go.tmpl`、`scaffold/templates/database/seeders/seeders.go.tmpl`、`scaffold/templates/database/factories/factories.go.tmpl`、`scaffold/templates/internal/policies/policies.go.tmpl`、`scaffold/integration_test.go`、`scaffold/integration_minimal_test.go`、`scaffold/scaffold_test.go`、`docs/architecture/scaffold.md`、`docs/manual/cli-scaffold.md`
- **依赖**：T9、T67、T112
- **验收线**：`go test ./scaffold -count=1` 与 `-race` 全绿；默认/最小生成项目 `go mod tidy && go build ./... && go test ./...` 通过；生成项目 serve/migrate/seed/SIGTERM 集成测试通过；不保留 init 全局注册依赖。
- **回归测试**：默认/minimal 生成、metadata、非空目录拒绝、make 生成、生成项目 build/test/serve/migrate/seed、policy/factory/seeder 显式注册。**状态**:已实现

### T137 `auth` RBAC provider 超时并发/生命周期保护（建议修复 · P2）
- **来源**：第一轮 P2-04；第二轮 P-05。
- **行为**：保持 `Authorizer`/`ContextAuthorizer`/`Policy` 公开接口与 403/503 可用性语义不变；为 `RBACAuthorizer` 的 provider 调用增加内部并发/生命周期保护，避免 provider 忽略 context 时无限累积 goroutine（超时仍返回 `ErrAuthorizerUnavailable`，缓存与 panic/错误 fail-closed 行为不变）；不新增策略功能、不修改 `Policy.Authorize` 签名；明确 provider 必须尊重 ctx 的文档契约。
- **文件**：`auth/authorizer.go`、`auth/authorizer_test.go`、`auth/regression_test.go`、`docs/architecture/auth.md`、`docs/manual/auth.md`
- **依赖**：T77、T79
- **验收线**：`go test ./auth ./middleware -count=1` 与 `-race` 全绿；provider 阻塞/超时/panic/取消场景有界并 fail-closed；权限缓存、角色/租户/guard 隔离与现有测试不回归。
- **回归测试**：慢 provider 多次未命中、超时/取消、panic 恢复、缓存失效/版本、403/503 映射、provider 恢复正常后可用。**状态**:已实现

### T138 `bootstrap/internal/cli` 强制 drain 超时后的 shutdown 语义（建议修复 · P2）
- **来源**：第二轮 P-08；第一轮关闭顺序审查。
- **行为**：保持 `Serve`、`shutdownServer` 公开/内部调用契约与现有先 HTTP drain、再 WebSocket、再 cleanup 顺序不变；明确并测试 `WaitActive` 超时后的行为：记录仍未退出 handler 数量/日志，避免在 handler 仍访问 DB/Redis 时无提示关闭资源；如需强制返回，提供可观测的明确失败/告警，不吞掉 `WaitActive` 错误；不新增 HTTP 功能或业务 API。
- **文件**：`bootstrap/internal/cli/serve.go`、`bootstrap/serve_test.go`、`bootstrap/internal/cli/run_test.go`、`docs/architecture/core-architecture.md`
- **依赖**：T8、T107
- **验收线**：`go test ./bootstrap ./bootstrap/internal/cli -count=1` 与 `-race` 全绿；正常 SIGTERM drain、阻塞 handler timeout、WebSocket shutdown 顺序测试通过；超时后 cleanup 行为有明确日志与断言。
- **回归测试**：`TestServeStarts`、SIGTERM drain、forced timeout handler、WebSocket close、资源 close hook 次数/顺序、cleanup 幂等。**状态**:已实现

### 阶段 11 总验收

- `go build ./...`
- `go vet ./...`
- `go test ./... -count=1`
- `go test -race ./... -count=1`
- `go build -tags axon_core ./...`
- `go test -tags axon_core ./filesystem/... ./sms/... ./mail/... ./queue/... -count=1`
- `go test ./scaffold -run 'TestGenerated(Project|MinimalProject)Builds' -count=1 -v`
- 有真实环境时执行 `AXON_TEST_REDIS_ADDR=<redis> go test ./integration -count=1 -v`,确认多实例 Redis 测试不再 skip;有 broker 环境时执行 `scripts/broker-integration.sh`。未配置环境时必须报告 skip,不得将 skip 记为通过。

### 暂缓 / 不修改清单（对应审查结论）

| 审查问题 | 分类 | 处置与依据 |
|---|---|---|
| Access token 无服务端撤销/黑名单（第一轮 P1-01） | **暂时不需要修改** | `docs/architecture/auth.md:57` 与 `docs/manual/auth.md:58` 已明确 access token 为无状态 JWT,撤销窗口等于 `jwt.ttl`;当前实现与设计一致。若业务要求即时强制下线,作为未来独立任务引入 token version/denylist,不与本轮锁修复混合。 |
| Session fixation 自动轮换/登录示例（第一轮 P2-08） | **暂时不需要修改;未来版本再考虑** | `Session.Regenerate` 已实现,`docs/architecture/session.md:42` 明确要求登录/提权后调用;当前未改生成模板登录流程,避免在本阶段加入示例功能。未来可在 scaffold 模板增加完整登录示例。 |
| Scaffold upgrade 命令/模板迁移（第一轮 P2-11） | **需要未来版本再考虑** | `docs/architecture/scaffold.md:142` Q-42 已明确暂不新增 upgrade 命令;当前 metadata 保持兼容。升级协议/模板迁移单独设计。 |
| `database.Migrator.Fresh` 公共 API production guard（第一轮 P2-12） | **需要未来版本再考虑** | 现有 CLI `migrate:fresh` 已有 `--force` production 保护(`bootstrap/internal/cli/migrate.go:90-113,158-188`);修改公共 API 需要单独兼容设计,不在本轮破坏签名。 |
| 默认 `server.trusted_proxies` 私网 CIDR 收紧（第二轮 C-13/P-10） | **需要未来版本再考虑** | 默认值与现有部署兼容性需产品决策;当前已在文档提示生产配置显式代理 CIDR,先不改变默认值避免破坏既有内网部署;后续如需收紧应单独立项并做迁移说明。 |
| memory rate limiter map 容量硬上限（第二轮 C-14） | **暂时不需要修改** | P3 资源优化;生产推荐 Redis 后端。未来可增加 LRU/hard cap,不与 P1/P2 生命周期修复混合。 |
| CSRF `Authorization: Bearer` 豁免细化到实际认证结果（第一轮 P1-03 子项） | **暂时不需要修改** | 当前设计文档明确无状态 JWT API 通过 Bearer 豁免(`docs/architecture/session.md:59`);跨站浏览器不能任意设置 Authorization 头,且生产 `csrf.enabled=false` 与 safe_methods 已由 T125 收紧。路线级认证方式细化留待未来若引入 cookie+JWT 混合认证时再设计。 |
| 多 Application 全局 fallback(PolicyRegistry/factory/seeder)彻底隔离 | **需要未来版本再考虑** | T136 先移除新生成项目的 init/全局注册依赖;既有兼容 fallback(`auth/policy.go:21-43`、`app_scope.go`)保留以不破坏旧应用,未来版本再提供完全 isolated registry 迁移。 |
| Session 文档 `cache.GetChecked` 与实际 `cache.Fetch` 名称漂移 | **建议修复（并入 T126 文档）** | 不单列任务;T126 同步修正 `docs/architecture/session.md`,保持错误感知语义不变。 |
| Config Load 期间进程 `.env` 临时环境变量对其他 goroutine 可见 | **需要未来版本再考虑** | 涉及 `.env` 兼容与环境加载模型调整;当前 `loadMu` 已保证多 Load 串行,单进程启动阶段风险可控;未来评估不修改进程 env 的加载实现。 |
| WebSocket `Send` 满缓冲静默丢弃（第二轮 C-12） | **未来版本再考虑** | 当前非阻塞发送是刻意慢客户端保护;未来统一增加 metrics/背压策略时单独实现,避免本轮为观测性引入新公开 API。 |
| `Lease.Acquire` 未套操作超时、默认 Fencer 仅进程内（第一轮 P3-02） | **暂时不需要修改** | Renew/Release 已有界,Acquire 当前由调用方 ctx 控制;默认 fencing token 文档已说明为进程内,跨实例由 database queue `locked_epoch` 等持久层字段承担;未来若统一分布式 Fencer 再单独立项。 |
| StaticHandler/raw route 绕过 Router 访问日志与全局安全中间件（第一轮 P3-03） | **暂时不需要修改** | 静态资源与 `/healthz`/`/readyz` raw 路由为明确设计边界,避免探针/静态资源触发 session/限流;当前文档已记录,未来需要统一安全头/访问日志时再设计外层适配。 |
| 多 guard 的 env-only 新建 / 未声明字段覆盖（第一轮 P3-04） | **暂时不需要修改** | env-only 新增 guard 仍不支持;TOML 已声明的 `[jwt.guards.<name>]` 字段可通过占位符或 `AXON_JWT_GUARDS_<NAME>_*` 覆盖（T162 明确字段级声明要求）；env-only 动态创建留待未来配置版本评估。 |
| `bootstrap/internal/cli` 强制 drain 超时后的活跃 handler 资源竞争（第二轮 P-08） | **建议修复（T138）** | 已拆为 T138 单独任务,不与 T125/T129 混合。 |

---

## 阶段 12 · 最终复审整改（T139–T148）

> 设计依据：2026-12-18 最终复审报告（F-01、F-02、F-03、F-05～F-13）。本阶段只修复有明确证据的问题；不重开 T1–T138 已完成任务，不改变公开 API/import 路径/配置结构，不引入 P3 架构优化。P3/加固项按「已接受边界 / 非问题」收敛，不设未来任务编号；既有暂缓事项见文末清单。

### 阶段 12 发布阻塞项

| 任务 | 来源 | 等级 | 发布阻塞内容 | 解除条件 |
|---|---|---|---|---|
| T139 | F-01/F-02/F-03 | **P1 + P2** | `httpclient` pre-send error 可触发 panic；内部状态 header 可伪造导致跨请求 body 混用；tracing/clone transport 下 streaming redirect 失败 | T139 验收与回归测试全绿；F-01 不再 panic |
| T140 | F-05 | P2 | `retry>0` reader 泄漏 `io.ReadCloser`，阻塞 reader 忽略 ctx/deadline | T140 验收与回归测试全绿 |
| T141 | F-06 | P2 | Notification dedup claim 在 sender panic 后保留，重试被静默跳过 | T141 验收与回归测试全绿 |
| T142 | F-07 | P2 | minimal profile 无 cipher，`seed` 无法写入 `crypt.Encrypted` 模型 | T142 验收与回归测试全绿 |
| T143 | F-08 | P2 | Session 锁失权后存储/状态已改变但返回失败，违背 fail-closed | T143 验收与回归测试全绿 |
| T144 | F-09 | P2（条件性） | legacy familyless refresh 重放不撤销 successor family | 保留兼容则 T144 通过；否则移除 legacy 分支并在文档声明 |
| T145 | F-10 | P2 | Lease.Release 瞬时后端错误后本地 held 永久污染 | T145 验收与回归测试全绿 |
| T146 | F-11 | P2 | RabbitMQ Close 被持锁网络 dial 阻塞，违反有界关闭 | T146 验收与回归测试全绿 |
| T147 | F-12 | P2 | database queue finish 无超时 `context.Background()`，关闭残留 goroutine/越界写入 | T147 验收与回归测试全绿 |
| T148 | F-13 | P2（门禁） | 发布脚本/手册 broker 测试命令指向 `./queue` 无测试可跑，产生假绿且不报告 SKIP | T148 验收与回归测试全绿 |

> 说明：F-04、F-14～F-17、F-21～F-32 为 P3/加固项，不进入上述阻塞清单，按阶段末「问题收敛结论」处理；F-18/F-19 不认定为确定 Bug，不立项；F-20 未复现，不纳入计划。

### 分类总览

| 任务 | 等级 | 分类 | 修改主题 | 依赖 |
|---|---|---|---|---|
| T139 | **P1** | **必须修复** | `httpclient` retry 条件 pre-send panic、内部状态传递安全、tracing 下 streaming redirect | T132、T31、T75 |
| T140 | **P2** | **必须修复** | `httpclient` retry>0 reader 关闭与请求 context/deadline 响应 | T139、T132 |
| T141 | **P2** | **必须修复** | `notification` 原子 dedup claim panic-safe 释放 | T133、T79 |
| T142 | **P2** | **必须修复** | `bootstrap` minimal profile cipher 装配与 `seed` 加密模型支持 | T65、T94、T16、T89 |
| T143 | **P2** | **必须修复** | `session` 分布式锁失权时 Save/Destroy/Regenerate 状态一致性 | T126、T69、T70、T79 |
| T144 | **P2（条件性）** | **必须修复/决策** | `auth` legacy familyless refresh 重放撤销 successor | T55、T123 |
| T145 | **P2** | **必须修复** | `lease` Release 后端错误后的本地状态清理与可复用性 | T79、T69 |
| T146 | **P2** | **必须修复** | `queue/drivers` RabbitMQ Close 不被 dial 锁阻塞 | T127、T118 |
| T147 | **P2** | **必须修复** | `queue/database` finish 使用有界 detached context | T127、T117 |
| T148 | **P2（门禁）** | **必须修复** | 发布脚本与队列手册 broker 测试命令、SKIP 门禁 | T76、T81、T118 |

### T139 `httpclient` retry 条件 pre-send panic 与内部状态传递安全（必须修复 · P1）

- **来源**：最终复审 F-01（P1）、F-02（P2）、F-03（P2）；T132 回归修补。
- **行为**：保持 `Client`、`R(ctx)`、`Get/Post/Put/Delete` 公开签名、retry/SafeURL/响应体上限/multipart 重放语义不变；修复：
  1. `retry>0` + 用户 retry condition + `executeBefore` pre-send error 不再触发 Resty nil-response panic，返回明确 error；
  2. 移除可预测且可被用户伪造的 `X-Axon-Internal-Request-State` header 状态协议，改用请求 context 或框架私有请求身份传递状态，避免跨请求 body 替换与误带 header 失败；
  3. tracing/cloned RoundTripper 下 `retry=0` streaming 请求的重定向不再因状态已消费而失败；
  4. 发送前移除所有内部 marker，确保状态在成功/错误/恢复路径清理。
- **文件**：`httpclient/client.go`、新增 `httpclient/request_state.go`、`httpclient/client_test.go`、`httpclient/regression_test.go`、新增 `httpclient/request_state_test.go`、`docs/architecture/httpclient.md`、`docs/manual/httpclient.md`
- **依赖**：T132、T31、T75
- **实施步骤**：
  1. 先新增 F-01/F-02/F-03 复现测试（pre-send error + retry condition、并发 A/B header 伪造、clone transport 302），确认当前失败。
  2. 用 `req.Context()` 内部 key 或按 `*http.Request` 身份绑定的私有状态替代 header token；删除 `internalRequestBodyHeader` 及可预测 `axon-<seq>` 协议。
  3. 取消 `SetRetryResetReaders(true)` 的全局 nil 风险路径，或以 nil-safe 的封装/升级方式重置 multipart reader；保留 T132 的 multipart 重放行为。
  4. 调整 `requestStateRoundTripper`/`OnBeforeRequest`/`OnError`/`OnAfterResponse` 与 redirect 生命周期，确保克隆 transport 下无残留 marker。
  5. 更新文档并运行目标包测试、race 与现有回归。
- **验收线**：`go test ./httpclient ./tracing -count=1`、`go test -race ./httpclient -count=1` 全绿；F-01/F-02/F-03 回归测试通过；现有 retry、multipart、SafeURL、重定向、响应上限测试不回归；`go build ./...` 通过。
- **回归测试**：`AddRetryCondition(err != nil)` + 非法 URL/非法 body + `Retry>0` 不 panic；并发 A/B 请求不互相取得 reader body；tracing/clone transport + `retry=0` POST 302 成功；正常 multipart `SetFileReader` 重试仍发送两次相同 payload；用户 header 不能伪造内部状态。
- **状态**:已实现

### T140 `httpclient` retry>0 reader 关闭与 context/deadline 响应（必须修复 · P2）

- **来源**：最终复审 F-05（P2，包含复核新增的 context 阻塞缺口）。
- **行为**：保持 `Client` 公开 API 和 `retry=0` 流式上传行为；`retry>0` 缓冲 `io.Reader` 时：
  1. 成功、超限拒绝、取消、读取错误路径均关闭原始 `io.ReadCloser`；
  2. 读取循环响应 `req.Context()` 的取消/deadline，取消时若 reader 实现 `io.Closer` 则关闭以解除阻塞；
  3. 明确文档契约：需要真正流式或不可取消 reader 时使用 `retry=0`，或提供可取消 reader。
- **文件**：`httpclient/client.go`、`httpclient/request_state.go`、`httpclient/regression_test.go`、新增 `httpclient/reader_lifecycle_test.go`、`docs/architecture/httpclient.md`、`docs/manual/httpclient.md`
- **依赖**：T139、T132
- **实施步骤**：
  1. 新增计数 `io.ReadCloser` 的 close 回归测试和阻塞 reader + 100ms ctx deadline 测试，确认当前失败。
  2. 调整 `readRetryBody` 接收请求 context，分块读取并检查 ctx；成功/超限/错误路径对原始 `io.ReadCloser` 做幂等关闭。
  3. 在 `OnBeforeRequest` 从 Resty `req.Context()` 传入 context；避免对 `retry=0` 流式路径增加缓冲。
  4. 更新 reader 契约文档，确认 T132 multipart/小 body 重试不回归。
- **验收线**：`go test ./httpclient -count=1`、`go test -race ./httpclient -count=1` 全绿；成功/超限路径 `ReadCloser.Close` 计数为 1；阻塞 reader 在 ctx 取消后不再无限挂起；涉及启动装配时 `go test ./bootstrap -run 'Test.*HTTPClient' -count=1` 通过。
- **回归测试**：`Retry=1` 小 body 成功关闭 reader；`Retry=2` 超限 body 不发送网络请求且关闭 reader；阻塞/慢速 reader 在 ctx 取消/超时时有界返回；`retry=0` 大 reader 仍不预缓冲；现有 SafeURL/redirect/retry 条件测试不回归。
- **状态**:已实现

### T141 `notification` 原子 dedup claim panic-safe 释放（必须修复 · P2）

- **来源**：最终复审 F-06（P2）。
- **行为**：保持 `Notifier` 公开 API、现有 dedup key/TTL 语义及正常失败释放行为不变；当 `sendOne` 或 sender/Notification 方法 panic 时，必须用 owner token 在 detached bounded context 中释放 claim，然后按原行为继续传播/由上层恢复，不能静默吞掉 panic；不影响队列重试和并发去重。
- **文件**：`notification/notification.go`、`notification/dedup_test.go`、`docs/architecture/notification.md`、`docs/manual/notification.md`
- **依赖**：T133、T79
- **实施步骤**：
  1. 新增 panic sender 回归测试：发送前 claim 存在，panic 后恢复，断言 claim 被删除且修复 sender 后重试可以再次发送。
  2. 将每个通道的 `sendOne` 包装为带 defer 的闭包；panic/error 时使用 `dedupCleanupContext` + `CompareAndDelete` 释放 claim；保留 panic 传播语义。
  3. 保持正常错误返回路径和释放失败 warning 行为；不修改 claim TTL，不做 dedup TTL 结构改造。
  4. 在文档中明确本轮只修 panic 释放；claim TTL=delivered TTL 的崩溃窗口作为已接受设计边界记录，不另立任务。
- **验收线**：`go test ./notification ./bootstrap -count=1`、`go test -race ./notification ./bootstrap -count=1` 全绿；现有并发只发送一次、失败释放、缓存故障不丢通知测试不回归；panic 后 claim 不存在且重试可发送。
- **回归测试**：mail/sms/ws sender panic；panic 后 claim owner 校验释放；普通 error 释放；释放失败 warning 保留；并发 Handle 同一 ID 仅一次成功。
- **状态**:已实现

### T142 `bootstrap` minimal profile cipher 装配与加密模型 seed 支持（必须修复 · P2）

- **来源**：最终复审 F-07（P2）。
- **行为**：保持 minimal profile 不连接 Redis/JWT/queue/WebSocket，不改变 full profile 行为；minimal profile 在提供有效 `Options.Cipher` 或 `cfg.App.Key`（含 previous keys）时构造并安装 cipher，使 `app.Cipher()`、DB scope `Cipher` 和 `crypt.Encrypted` 写入可用；支持 owner-checked 关闭清理。若 `cfg.App.Key` 与 `Options.Cipher` 均缺失，保持现有维护命令可运行但在文档/测试中明确加密模型不可用；若 key 已配置但无效，启动返回明确错误。
- **文件**：`bootstrap/internal/assemble/minimal.go`、`bootstrap/internal/bootflow/flow.go`、`bootstrap/internal/assemble/cipher_cookie.go`（抽取可复用 cipher 构造 helper，如需要）、新增 `bootstrap/minimal_cipher_test.go`、`docs/manual/bootstrap-config.md`、`docs/manual/cli-scaffold.md`
- **依赖**：T65、T94、T16、T89
- **实施步骤**：
  1. 将 full profile 的 cipher 解析/安装逻辑抽成内部 helper（支持 `opts.Cipher` 或 `app.key`/`app.previous_key(s)`），不改变公开 API。
  2. 将 `bootstrap.Options`（至少 Cipher/key 相关字段）传入 minimal 装配路径；在创建 DB Manager/设置 Scope 前调用 `app.SetCipher`，确保 `Scope.Cipher` 非 nil。
  3. 注册 owner-checked close hook（与 full profile 一致，不恢复已关闭/被覆盖的默认 cipher）；无 key 时保持明确的 nil 文档契约。
  4. 增加 minimal + 含 `crypt.Encrypted` 的 seeder/model 回归测试；更新 minimal profile 文档。
- **验收线**：`go test ./bootstrap ./bootstrap/internal/assemble ./bootstrap/internal/bootflow -count=1`、`go test -race ./bootstrap ./bootstrap/internal/assemble -count=1` 全绿；minimal + 有效 `app.key` 的加密 seeder 写入成功；`Options.Cipher` 注入优先且可用；无效 key 失败清晰；现有 `scaffold` minimal/default 生成项目测试不回归。
- **回归测试**：有效 key 的 `seed` 写入/读取 `crypt.Encrypted`；`Options.Cipher` 注入对象身份；无效 key 启动错误；无 key 下明确定义行为；full profile `cipher/cookie` 现有测试不回归。
- **状态**:已实现

### T143 `session` 分布式锁失权时状态一致性（必须修复 · P2）

- **来源**：最终复审 F-08（P2）。
- **行为**：保持 `session.Manager`/`Session` 公开 API、错误语义、现有本地锁与 cache 超时行为不变；为分布式锁临界区提供由 heartbeat `OnLost` 取消的内部 context，Save/Destroy/Regenerate 使用该 context 执行 store/delete/load；在清空 pending/dirty、切换 ID、写 cookie 前再次检查 ctx/lease 失权，失权时保持 pending/dirty 并返回错误，不发出成功 cookie。遵守 ctx 的 built-in cache 后端不得在失权后提交；对忽略 ctx 的自定义 store 记录已知后端契约边界。
- **文件**：`session/manager.go`、`session/lock.go`、`session/session.go`、`session/session_test.go`、`docs/architecture/session.md`、`docs/manual/session.md`
- **依赖**：T126、T69、T70、T79
- **实施步骤**：
  1. 新增/增强失权回归测试：Save（以及 Destroy/Regenerate）期间 `CompareAndRenew` 失权，断言不写成功 cookie、不清空 pending/dirty；遵守 ctx 的慢 store 不提交写入。
  2. 修改 `lockDistributedContext` 返回的内部锁句柄携带临界区 context；`HeartbeatHooks{OnLost: cancelCritical}` 取消临界区 ctx，同时保留请求 ctx 的原有取消传播。
  3. 将 `saveContext`/`destroyContext`/`regenerateContext` 的 load/store/delete 改用临界区 ctx；在清理内存状态前检查失权；失权分支返回现有 `distributed lock lost` 错误语义。
  4. 保持 `SyncCookie` 失败时不输出 session cookie 的行为；更新文档说明自定义 store 应尊重 context。
- **验收线**：`go test ./session ./middleware -count=1`、`go test -race ./session ./middleware -count=1` 全绿；失权测试断言存储/pending/cookie 不变量；现有并发共享 Redis、lazy session、store outage、lock timeout 测试不回归。
- **回归测试**：Save 慢 store 失权；Destroy/Regenerate 失权；unlock CompareAndDelete 错误；请求 ctx 取消；并发旋转/Destroy 不复活旧 session。
- **状态**:已实现

### T144 `auth` legacy familyless refresh 重放撤销 successor（必须修复/决策 · P2，条件性）

- **来源**：最终复审 F-09（P2，条件性）。
- **行为**：保持 `Sign`/`Refresh`/`Revoke`/`RevokeAll` 公开签名、现代带 `fam` token 语义和错误文本兼容；若继续接受 familyless legacy refresh token，当旧 token 被重放（legacy key 真实 miss）时必须撤销当前 guard/user 的全部 refresh family（保守撤销，避免留下 attacker 已轮换的 successor），并返回 reuse 错误；若产品确认不再支持 legacy token，则移除 legacy 兼容分支并在文档/解析阶段明确拒绝。cache backend 暂时不可用时不执行撤销（保持 T70 fail-closed 语义）。
- **文件**：`auth/jwt.go`、`auth/auth_test.go`、`auth/regression_test.go`、新增 `auth/legacy_refresh_test.go`、`docs/architecture/auth.md`、`docs/manual/auth.md`
- **依赖**：T55、T123
- **实施步骤**：
  1. 新增 familyless legacy token 回归测试：首次 Refresh 成功生成 successor；重放旧 token 后断言 successor 被撤销/拒绝。
  2. 在 legacy 分支真实 miss（非 cache error）时，使用有界 `deletePrefixBounded` 撤销 `refreshKeyPrefix + guard + ":" + encodedUser + ":"` 前缀；保留 cache error 分支不撤销。
  3. 若不保留 legacy 兼容，删除 familyless 分支并明确在 `Refresh` 返回不支持错误；更新文档。
  4. 确认现代 family token 重用检测、Revoke/RevokeAll 行为不回归。
- **验收线**：`go test ./auth ./cache -count=1`、`go test -race ./auth -count=1` 全绿；legacy 重放回归测试通过；现代 token 重放、cache unavailable、并发 Sign/Refresh/RevokeAll 测试不回归。
- **回归测试**：legacy 首次刷新成功；legacy 重放成功后 successor 被拒绝；cache 读取错误不触发撤销；现代 family token 重用检测仍撤销单 family；现代 `Revoke`/`RevokeAll` 行为不变。
- **状态**:已实现

### T145 `lease` Release 错误后的本地状态清理与复用（必须修复 · P2）

- **来源**：最终复审 F-10（P2）。
- **行为**：保持 `Lease`/`Lock` 公开 API、owner token 校验、错误返回语义不变；`Lease.Release` 在 `CompareAndDelete` 返回后端错误时必须清除本地 `held/owner`（并标记 lost/使 acquisition 结束），使后续 `Acquire` 由后端真实状态决定，不再永久返回 `ErrNotAcquired`；`Do`/`DoContext` 的 defer 清理复用该语义；错误仍返回给调用方。
- **文件**：`lease/lease.go`、`lease/regression_test.go`、`lease/lease_test.go`、`lock/lock_test.go`、`docs/architecture/lock.md`、`docs/manual/cache-redis-lock.md`
- **依赖**：T79、T69
- **实施步骤**：
  1. 新增一次 CompareAndDelete error 的回归测试，复现同实例第二次 Do/Acquire 当前返回 `ErrNotAcquired`。
  2. 修改 `Lease.Release` 错误分支：清理 held/owner、标记 lost 后返回原始 error；确保 `lost` 状态不会导致后续新 Acquire 被错误拒绝。
  3. 更新文档说明 Release error 后本地不再持有旧 acquisition，后端键由租约 TTL/后续 Acquire 决定。
- **验收线**：`go test ./lease ./lock ./auth ./session ./cron -count=1`、`go test -race ./lease ./lock -count=1` 全绿；错误一次后 key 被清除/过期时可重新 Acquire；stale owner 不删新 owner 键。
- **回归测试**：Release error 后复用；Do panic 清理；Renew lost；owner 校验；FencingToken 递增与 CheckFencing；现有 lock/cron/session lease 测试不回归。
- **状态**:已实现

### T146 `queue/drivers` RabbitMQ Close 不被 dial 锁阻塞（必须修复 · P2）

- **来源**：最终复审 F-11（P2）。
- **行为**：保持 `queue.Queue` 公开 API、AMQP 拓扑/confirm/mandatory/重连语义不变；不在持有 `q.mu` 时执行网络 dial；`Close` 先设置 closed 并取消/等待 consumer registry（有界），再关闭连接；并发 dial 在发现 closed 后关闭新连接且不安装为 active conn；Publish/Consume 仍可懒重连。
- **文件**：`queue/drivers/rabbitmq.go`、`queue/drivers/rabbitmq_test.go`、`docs/architecture/queue.md`、`docs/manual/queue.md`
- **依赖**：T127、T118
- **实施步骤**：
  1. 用现有 fake/dial hook 新增阻塞 dial + 并发 Close 回归测试，确认当前 Close 被 q.mu 阻塞。
  2. 重构连接状态：锁外执行 dial，使用单飞/状态重检（closed/已有连接）后再安装连接；dial 期间 Close 可立即设置 closed、取消 consumers。
  3. Close 完成时关闭已建立连接，并确保延迟返回的 dial 连接被关闭；保持 watcher/invalidateConn 行为。
  4. 运行 RabbitMQ 单测/build-tag 组合；真实 broker 测试仍按环境变量 gate。
- **验收线**：`go test ./queue/... -count=1`、`go test -race ./queue/drivers ./queue -count=1` 全绿；阻塞 dial 下 `Close` 在 1s 有界内返回且 consumers 已取消；现有 RabbitMQ 单测/兼容构造器/Confirm 测试不回归；未配置 broker 时集成测试明确 SKIP。
- **回归测试**：阻塞 dial + Close；并发 getConn/Publish；连接断开重连；mandatory return/nack/timeout；build tags（`axon_core`/`axon_no_rabbitmq` 等）。
- **状态**:已实现

### T147 `queue/database` finish 有界 detached context（必须修复 · P2）

- **来源**：最终复审 F-12（P2）。
- **行为**：保持 database queue 的 at-least-once、lease/epoch fencing、Retry/DLQ 语义和公开 `Queue` API 不变；`finish` 在调用方 ctx 已取消/关闭时，Ack/Retry/DeadLetter 的 GORM 更新/事务改用 bounded detached context（内部常量超时，沿用 `context.WithoutCancel` 保留值），不再使用无超时 `context.Background()`；超时返回错误并记录，不能无限阻塞 worker/Consume。
- **文件**：`queue/database.go`、`queue/database_worker.go`、`queue/database_finish_test.go`、`docs/architecture/queue.md`、`docs/manual/queue.md`
- **依赖**：T127、T117
- **实施步骤**：
  1. 增加可注入阻塞的 finish DB 操作回归测试，模拟 Ack/Retry/DLQ 在关闭期间阻塞，确认当前 `Consume`/worker 挂起。
  2. 定义内部 bounded finish timeout（常量，不新增配置 API）；`finish` 使用 `context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)` 执行 DB 操作/事务。
  3. 保留 token/epoch 条件更新语义；超时错误上升为任务错误/日志，确保行不会被错误删除或重复写入。
  4. 更新队列文档说明关闭时 finish 边界。
- **验收线**：`go test ./queue -count=1`、`go test -race ./queue -count=1`、`go test -tags axon_core ./queue -count=1` 全绿；阻塞 finish 场景在 bound 内退出；现有数据库队列 lease/DLQ/retry/close 测试不回归。
- **回归测试**：阻塞 Ack/Retry/DeadLetter finish；外部 ctx cancel + Close；lease lost 时 finish 不越权写；现有 consumer close 测试。
- **状态**:已实现

### T148 发布脚本与队列手册 broker 测试门禁（必须修复 · P2，门禁）

- **来源**：最终复审 F-13（P2）。
- **行为**：保持发布脚本整体流程（build/vet/test/race/scaffold 冒烟/多实例 integration/真实外部服务 gate）不变；将 broker 集成测试命令改为实际覆盖 `queue/drivers` 的包路径；未配置 broker 环境时必须明确报告 3 条 SKIP，配置了不可达 broker 时必须失败，禁止出现 `no tests to run` 被当成通过；同步手册命令。
- **文件**：`scripts/verify-release.sh`、`docs/manual/queue.md`（仅修改 broker 测试命令；F-32 文档债务不单独立项）
- **依赖**：T76、T81、T118
- **实施步骤**：
  1. 将脚本命令改为 `go test ./queue/... -run '^TestBrokerIntegration' -count=1 -v`（或 `./queue/drivers`），并检查日志中不得出现 `testing: warning: no tests to run`。
  2. 对无环境分支断言日志包含 RabbitMQ/NSQ/RocketMQ 三条 SKIP 原因；有环境则要求真实执行并通过。
  3. 更新 `docs/manual/queue.md` 的测试命令；不改动无关 gate 步骤。
  4. 用无 broker 环境执行脚本对应步骤，验证输出 3 条 SKIP。
- **验收线**：`bash -n scripts/verify-release.sh` 通过；在未设置 `AXON_TEST_RABBITMQ_URL`/`AXON_TEST_NSQ_NSQD`/`AXON_TEST_ROCKETMQ_ENDPOINT` 时，脚本 broker 步骤明确报告 3 条 SKIP（不是 `no tests to run`）；`go test ./queue/drivers -run '^TestBrokerIntegration' -count=1 -v` 结果符合 gate；`go test ./queue/... -count=1` 不回归。
- **回归测试**：脚本 shell 语法检查；无 broker 日志断言；配置不可达 broker 的失败路径（可在 CI 模拟）；手册命令与实际包路径一致。
- **状态**:已实现

### 阶段 12 总验收

- `go build ./...`
- `go vet ./...`
- `go test ./... -count=1`
- `go test -race ./... -count=1`
- `go test ./httpclient ./notification ./session ./auth ./lease ./queue ./bootstrap ./bootstrap/internal/assemble ./bootstrap/internal/bootflow -count=1`
- `go test -race ./httpclient ./notification ./session ./auth ./lease ./queue -count=1`
- `go test -tags axon_core ./filesystem/... ./sms/... ./mail/... ./queue/... -count=1`
- `go test ./scaffold -run 'TestGenerated(Project|MinimalProject)Builds' -count=1 -v`
- 有真实环境时执行 `AXON_TEST_REDIS_ADDR=<redis> go test ./integration -count=1 -v` 与 `scripts/broker-integration.sh`；未配置环境时必须报告 SKIP，禁止将 SKIP 记为通过。

### 阶段 12 问题收敛结论（不设未来任务）

> 按收敛口径：纯 P3/加固项不再建立未来任务编号；每项明确为「已接受边界」或「非问题/不修」，不进入待办。既有暂缓事项继续保留在文末《暂缓 / 不修改清单》；真正需要某能力时，由明确的版本需求重新立项，不预先编号。

| 原编号 | 事项 | 收敛结论 | 说明 |
|---|---|---|---|
| F-04 | `httpclient` 超限 retry reader 仍走本地退避 | **非问题（删除）** | 超限 body 不发送网络请求且返回清晰错误，仅额外等待退避时间；不构成正确性/安全缺陷，不单独立项 |
| F-14 | Redis cache TTL `-1` 与 KEEPTTL | **已接受边界** | Redis `-1` 保留其原生 KEEPTTL 语义；跨后端负 TTL 不作为公开契约 |
| F-15 | Config Section Store 并发第二个 Close 提前返回 | **非问题（设计边界）** | `Close` 幂等、首个调用者执行 bounded drain；不承诺并发第二调用作为 barrier |
| F-16 | Session 构造器未强制 `SameSite=None => Secure` | **已接受边界** | 启动 `configcheck` 已强制配置校验；直接 `session.New`/`Options.Session` 由调用方负责，文档约束即可 |
| F-17 | WebSocket 默认同源检查忽略 scheme | **已接受边界** | 默认检查按 host；需要严格跨 scheme 隔离时显式配置 `allowed_origins` |
| F-21 | RBAC `InvalidateAll/InvalidateUser` 使用无超时 context | **已接受边界** | 超时跟随 cache 后端（Redis 有客户端超时；database cache 慢 DB 属运维边界） |
| F-22 | Redis 延迟队列 key 后缀冲突 | **已接受边界** | topic 命名不得使用保留后缀 `:delay` / `:delay:data`，作为命名约定 |
| F-23 | `database.Manager.Close` 后可 lazy reopen | **非问题（调用约定）** | `Close` 后不得继续调用 DB；T138 残余 handler 竞争已文档化 |
| F-24 | database queue poller 取消时等待 30s lease | **已接受边界** | at-least-once 不丢消息，最长等待 lease 回收；不设任务 |
| F-25 | Multipart 恰好 10000 个满 part 被拒绝 | **已接受边界** | 单次 multipart 最多 10000 part，恰好全满边界按超限处理 |
| F-26 | Logger GORM 全局 hook 并发构造写竞争 | **非问题（使用边界）** | 正常 bootstrap 串行构造 adapter；并发直接构造/多 app 同时初始化非支持用法 |
| F-27 | Standalone `minimal` 包不关闭 Config Store/忽略 Shutdown timeout | **已接受边界** | 完整生命周期使用 bootstrap；standalone minimal 不承诺 ConfigSections watcher/强制超时收尾 |
| F-28 | `Application.CryptScope().SetDefault` 不登记 Close | **非问题（调用约定）** | 需要 Application 管理 cipher 生命周期时使用 `app.SetCipher`/`Options.Cipher`；直接操作 Scope 由调用方管理 |
| F-29 | Minimal profile `routes:list` 不含 health 路由/跳过部分校验 | **非问题（设计边界）** | minimal `routes:list` 只列业务路由；`/healthz`、`/readyz` 由 serve 注册，不设任务 |
| F-30 | 生成项目 `worker`/`token:issue` 在关闭能力后 nil panic | **已接受边界** | 这两个命令要求对应 queue/JWT 能力启用；关闭能力后不使用对应命令 |
| F-31 | 细粒度 build tag 下部分测试被排除 | **非问题（测试治理）** | 当前测试 tag 组织不影响正式支持构建矩阵；不设任务 |
| F-32 | 文档/架构描述漂移 | **已接受边界（文档债务）** | 非运行时阻塞，不单独立项；随下次触碰对应文档/发布说明修正，不宣称旧行为 |
| F-06 崩溃窗口 | Notification claim TTL=delivered TTL | **已接受边界** | T133 采用 at-most-once 崩溃窗口；T141 在文档注明，不做 TTL 分离 |
| F-18 | Cookie 签名/加密值未绑定名称 | **非问题（加固建议）** | 当前 API 未承诺名称绑定，属可选防御性加固 |
| F-19 | `Route.Raw()` 允许非 GET | **非问题（设计边界）** | 显式逃生口且已禁止 Raw+Auth/权限/中间件；由调用方负责 |
| F-20 | refresh 锁失权 orphan refresh key | **非问题（待验证，未纳入计划）** | 仅理论时序、未复现；若后续出现可重复现象再作为新问题处理 |

> 说明：既有暂缓事项（access token 无服务端撤销窗口、Session fixation 自动轮换、scaffold upgrade、`Migrator.Fresh` 公共 API guard、`trusted_proxies` 默认收紧、memory rate limiter 硬上限、CSRF Bearer 豁免细化、全局 fallback registry 隔离、`.env` 环境可见性、WebSocket Send 背压、Lease.Acquire 超时/Fencer、StaticHandler/raw 外层中间件、多 guard env-only 新建/未声明字段覆盖、T138 强制 drain 强保证）继续保留在文末《暂缓 / 不修改清单》的原因说明中，不重复编号，也不自动转为待办；只有提出明确版本需求时再重新立项。

---

## 阶段 13 · 增量功能（T149–T162）

> 来源：2026-12-18 用户新增需求；不改变阶段 12 收敛结论与既有暂缓清单。

### T149 CLI AI Agent 指南生成（`axon agent:init` / `AGENTS.md` / Skill）（P2）

- **来源**：用户需求「新增命令生成框架 skill / AGENTS.md 方便使用框架开发」；按默认决策确认：命令名 `axon agent:init`、`axon new` 自带 `AGENTS.md`、`--skill` 可选生成 `SKILL.md`、默认拒绝覆盖需 `--force`、框架仓库也可执行。
- **行为**：新增 `scaffold.GenerateAgentGuide` 与内嵌 `agent_assets/{default,minimal,framework}` 模板，生成项目 `AGENTS.md`（含 module/应用名/模板/框架版本/命令/目录与扩展约定/验证命令，minimal 不宣称不存在的分层与命令）；`axon new` 默认产出 `AGENTS.md`；新增 `axon agent:init [--skill] [--force] [--skill-dir]`，`--skill` 生成含 `name`/`description` frontmatter 的 `SKILL.md`（默认 `.claude/skills/axon/SKILL.md`），目标存在默认报错、`--force` 覆盖，多目标先预检/渲染后原子写；框架仓库（module `github.com/yekern/axon`）生成框架开发版指南。不调用模型/不联网、不改业务代码、不自动探测能力开关。
- **文件**：`scaffold/agent.go`、`scaffold/agent_assets/**`、`scaffold/scaffold.go`、`scaffold/agent_test.go`、`scaffold/scaffold_test.go`、`scaffold/minimal_test.go`、`cmd/internal/axoncli/agent.go`、`cmd/internal/axoncli/agent_test.go`、`cmd/internal/axoncli/cli.go`、`docs/architecture/agent-guide.md`、`docs/README.md`、`docs/architecture/scaffold.md`、`docs/manual/cli-scaffold.md`
- **验收线**：`go build ./...`、`go vet ./...`、`go test ./scaffold ./cmd/internal/axoncli -count=1` 通过；default/minimal 生成项目均含匹配模板的 `AGENTS.md`；`agent:init --force --skill` 生成 `AGENTS.md` 与 `SKILL.md`；已有目标无 `--force` 报错且不写任何目标；框架仓库/非项目/损坏 metadata 分支有测试；CLI 冒烟 `go run ./cmd/axon agent:init` 可用。
- **回归测试**：default/minimal 生成与模板内容边界；`agent:init` 重新生成、覆盖保护、skill 冲突预检、自定义 skill 目录、框架仓库模式、非 Axon 目录；`axon new` 生成项目构建/测试不回归（`scaffold` 集成测试）。
- **验收结果**：2026-12-18 执行 `go build ./...`、`go vet ./...`、`go test ./scaffold ./cmd/internal/axoncli -count=1` 全部通过；CLI 冒烟 `axon new` 生成 `AGENTS.md`，`axon agent:init` 无 `--force` 报错、`--force --skill` 生成 `AGENTS.md` 与 `.claude/skills/axon/SKILL.md`。
- **状态**：已实现

### T150 CLI 版本输出（`axon --version` / `-v` / `axon version`）（P2）

- **来源**：2026-12-18 用户需求「CLI 支持 version 输出版本号，便于验证 go install 是否最新」。
- **行为**：框架 CLI 版本不再硬编码，默认从 Go build info 解析 `go install ...@vX.Y.Z` 的模块版本（本地源码构建读取本地 VCS 版本如 `v0.2.2+dirty`，缺少版本信息时输出 `dev`），仍支持 `-ldflags -X github.com/yekern/axon/cmd/internal/axoncli.Version=...` 覆盖；root command 设置 `Version` 后自动支持 `--version`/`-v`，并新增 `version` 子命令；`bootstrap.NewRootCommand` 同步让生成项目支持 `--version`/`version` 输出应用版本。不改变其他命令行为。
- **文件**：`cmd/internal/axoncli/cli.go`、`cmd/internal/axoncli/cli_test.go`、`bootstrap/internal/cli/root.go`、`bootstrap/internal/cli/version.go`、`bootstrap/run_test.go`、`README.md`、`docs/manual/{getting-started.md,cli-scaffold.md}`、`docs/architecture/core-architecture.md`
- **验收线**：`go build ./...`、`go vet ./...`、`go test ./bootstrap ./cmd/internal/axoncli -count=1` 通过；本地 `axon --version`/`-v`/`version` 输出一致的 build info 版本（无版本信息时为 `dev`）；`go install ...@vX.Y.Z` 安装后输出对应 tag；生成项目 `go run . --version`/`version` 输出应用版本。
- **回归测试**：`--version`/`-v`/`version` 三入口输出一致；无版本配置时回退 `dev`；root 子命令集合包含 `version`。
- **验收结果**：2026-12-18 执行 `go build ./...`、`go vet ./...`、`go test ./bootstrap ./cmd/internal/axoncli -count=1` 全部通过；本地源码构建 `--version`/`-v`/`version` 均输出 `axon version v0.2.2+dirty`（build info VCS 版本）。
- **状态**：已实现

### T151 `axon make` 子目录输出（全部 Go 生成器）（P2）

- **来源**：2026-12-18 使用反馈「`axon make service|handler|request` 当前只支持扁平输出到 `internal/services|handlers|requests` 根目录，不支持指定子目录」+ 追问「多模块应用所有 make 都应支持子目录」。
- **行为**：除 `migration` 外全部 17 类 Go 生成器支持 `<dir>/<Name>` 子目录前缀（含多级目录，如 `api/v1/User`），输出到各自目标目录下的 `<dir>/<name>.go`（`provider`/`middleware` 在 `app/<dir>/` 保留文件名前缀，`command` 在 `app/console/<dir>/`；`test` 与 `handler` 同目录），生成文件 `package` 取最后一级目录名；`repository` 自动导入同 `<dir>` 的 `internal/models/<dir>` 包（根目录仍导入 `internal/models`）。子目录 `event`/`listener`/`job`/`policy`/`task`/`factory`/`seeder` 生成独立包内的注册文件，通过对应根注册包的导出入口（`events.Register`/`listeners.Handle`/`jobs.Register`/`policies.Register`/`tasks.Register`/`factories.Register`/`seeders.Register`）登记，需在模块 Provider/装配处 import 该子包（可空白导入）触发 init；根项目模板为 `policies`/`factories`/`seeders` 新增导出 `Register` 包装。目录段限制为小写 Go 标识符且非 Go 关键字，拒绝 `..`、空段、绝对路径、反斜杠等越界写法，保留覆盖保护与原子写入；`migration` 保持 `migrations/*.sql` 扁平输出（goose 只扫描根目录）。同步更新 CLI help、生成项目 README/AGENTS 模板与架构/手册文档。
- **文件**：`scaffold/make.go`、`scaffold/templates/make/*.go.tmpl`、`scaffold/templates/internal/policies/policies.go.tmpl`、`scaffold/templates/database/{factories/factories.go,seeders/seeders.go}.tmpl`、`scaffold/make_test.go`、`scaffold/integration_test.go`、`cmd/internal/axoncli/{make.go,cli_test.go}`、`scaffold/templates/README.md.tmpl`、`scaffold/agent_assets/default/AGENTS.md.tmpl`、`docs/architecture/scaffold.md`、`docs/manual/cli-scaffold.md`、`docs/README.md`
- **验收线**：`go build ./...`、`go vet ./...`、`go test ./scaffold ./cmd/internal/axoncli -count=1` 通过；17 类 Go 生成器子目录输出到正确路径/package 且可编译（生成项目 `go build ./... && go test ./...` 通过）；`repository` 子目录引用 `models "…/internal/models/<dir>"`；子目录 `event`/`listener`/`job`/`policy`/`task`/`factory`/`seeder` 在 import 后向根注册包登记；非法目录名/越界路径和 `migration` 子目录均报错且不写文件。
- **回归测试**：全部 17 类子目录生成与 package/路径断言；嵌套目录包名；`repository` 同目录模型导入；子目录注册代码与根注册导出 `Register`；非法路径/关键字/越界与 `migration` 拒绝；CLI `make handler admin/User`；生成项目集成测试编译/测试子目录生成物与 scoped 注册表；原有扁平生成不回归。
- **验收结果**：2026-12-18 执行 `go build ./...`、`go vet ./...`、`go test ./scaffold -short -count=1`、`go test ./cmd/internal/axoncli -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v` 全部通过；生成项目集成测试覆盖全部 17 类子目录生成物的 tidy/build/test、子目录注册包 import 后的 scoped registry 校验与 serve smoke。
- **状态**：已实现

### T152 生成项目迁移目录调整到 `database/migrations/`（P2）

- **来源**：2026-12-18 使用反馈「目录生成模板里 migrations 应该在 database 下，和 seeder 放在一起」。
- **行为**：`axon new` 默认模板把 starter 迁移从顶层 `migrations/00001_create_posts.sql` 移到 `database/migrations/00001_create_posts.sql`（模板文件与 `scaffold.emptyDirs` 同步）；`axon make migration` 默认写入 `database/migrations/`，`database.Migrator` 默认目录与 `go run . migrate` / `migrate:status` / `migrate:fresh` CLI 目录改为 `./database/migrations`；旧项目仅存在顶层 `migrations/` 时保留兼容回退（CLI 与 `make migration` 都优先新目录，检测到仅旧目录则继续使用旧目录），避免已有项目升级后迁移丢失。其余 17 类生成器子目录规则与命令行为不变。
- **文件**：`scaffold/templates/database/migrations/00001_create_posts.sql.tmpl`（移动）、`scaffold/{plan.go,make.go,make_test.go,scaffold_test.go}`、`bootstrap/internal/cli/{migrate.go,run_test.go}`、`bootstrap/run_test.go`、`database/internal/migrate/provider.go`、`cmd/internal/axoncli/make.go`、`scaffold/templates/README.md.tmpl`、`scaffold/agent_assets/default/{AGENTS.md,SKILL.md}.tmpl`、`README.md`、`docs/{architecture/scaffold.md,architecture/database.md,manual/cli-scaffold.md,manual/getting-started.md,manual/project-structure.md,manual/README.md,manual/database.md,manual/configuration.md}`
- **验收线**：`go build ./...`、`go vet ./...`、`go test ./scaffold ./bootstrap/... ./database ./cmd/internal/axoncli -count=1` 通过；生成项目含 `database/migrations/00001_create_posts.sql` 且不含顶层 `migrations/`；`axon make migration` 写入 `database/migrations/`；旧项目仅顶层 `migrations/` 时 CLI 与 `make migration` 回退兼容；生成项目集成测试 migrate/seed/serve smoke 通过。
- **回归测试**：模板单测路径；`make migration` 新路径/旧布局兼容；migrate CLI 新路径/旧布局回退；生成项目 `go mod tidy/build/test`、migrate/seed、serve smoke。
- **验收结果**：2026-12-18 执行 `go build ./...`、`go vet ./...`、`go test ./scaffold -short -count=1`、`go test ./bootstrap/internal/cli ./bootstrap ./database ./cmd/internal/axoncli -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v` 全部通过；生成项目集成测试覆盖新迁移目录的 tidy/build/test、migrate/seed 与 serve smoke。
- **状态**：已实现

### T153 `make provider`/`middleware` 默认输出到 `app/providers/` 与 `app/middleware/` 子包（P2）

- **来源**：2026-12-18 使用反馈「make middleware 还有 provider 都直接写在 app 根目录下不好，应该放在子包下」。
- **行为**：`axon make provider <Name>` 默认生成 `app/providers/<name>.go`（`package providers`，不再生成 `app/provider_<name>.go`）；`axon make middleware <Name>` 默认生成 `app/middleware/<name>.go`（`package middleware`，不再生成 `app/middleware_<name>.go`）。子目录前缀改为在对应子包下继续分层：`provider billing/Invoice` → `app/providers/billing/invoice.go`（`package billing`），`middleware billing/Auth` → `app/middleware/billing/auth.go`（`package billing`）；生成模板注释附带导入路径，`app/providers.go`/`app/middleware.go` 引导 import 生成包后加入 `providerList(...)`/`Middleware()`。其余 kind 路径与 17 类 Go 生成器子目录规则不变；starter 自带 `app/provider_*.go`/`app/middleware.go` 接线文件保持原位。
- **文件**：`scaffold/make.go`、`scaffold/templates/make/{provider,middleware}.go.tmpl`、`scaffold/templates/app/{providers,middleware}.go.tmpl`、`scaffold/make_test.go`、`scaffold/integration_test.go`、`cmd/internal/axoncli/make.go`、`scaffold/templates/README.md.tmpl`、`scaffold/agent_assets/default/{AGENTS.md,SKILL.md}.tmpl`、`docs/architecture/{scaffold.md,framework-overview.md}`、`docs/manual/{cli-scaffold.md,project-structure.md}`
- **验收线**：`go test ./scaffold -short -count=1`、`go test ./cmd/internal/axoncli -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v`、`go build ./...`、`go vet ./...` 通过；默认 provider/middleware 生成到 `app/providers/<name>.go`、`app/middleware/<name>.go`（package providers/middleware）且不再写 app 根；子目录生成到 `app/providers/<dir>/<name>.go`、`app/middleware/<dir>/<name>.go`；生成项目可编译测试。
- **回归测试**：默认/子目录 provider & middleware 路径、包名与 import 提示断言；旧根路径不再生成断言；生成项目集成测试包含默认与子目录 provider/middleware 生成物并 tidy/build/test。
- **验收结果**：2026-12-18 执行 `go build ./...`、`go vet ./...`、`go test ./scaffold -short -count=1`、`go test ./cmd/internal/axoncli -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v` 全部通过。
- **状态**：已实现

### T154 路由组级 Auth/Guard 元数据继承（P2）

- **来源**：2026-12-18 使用反馈「路由每条都要写 Auth 和 Guard 不方便；公开接口写上面，再建一个组标注需要登录和使用哪个 Guard，组下路由应自动继承」。
- **行为**：`router.Group` 新增链式 `Auth()`、`AuthOptional()`、`Guard(name)`；组级元数据在路由注册时复制到 `Route`，并继承给之后创建的子组；路由级 `.Auth()/.AuthOptional()/.Guard()` 可覆盖组级值。组级 `.Auth()` 同样触发 `buildChain` 的 `AuthRequired` CSRF 豁免、OpenAPI 安全声明与启动期 `authFactory` 校验；权限码 `.Perm(...)` 与 `.Name(...)` 仍按路由声明；匿名分组/早期路由不受之后组级设置影响。生成项目 `app/routes/api.go` 示例改为公开路由在上、受保护子组 `api.Group("").Auth()` 在下；同步 HTTP/Auth/中间件/核心架构文档与生成模板说明。
- **文件**：`router/{group.go,router.go,group_test.go}`、`scaffold/templates/app/routes/api.go.tmpl`、`scaffold/scaffold_test.go`、`scaffold/integration_test.go`、`scaffold/templates/README.md.tmpl`、`scaffold/agent_assets/default/AGENTS.md.tmpl`、`docs/manual/{http.md,auth.md,api-docs.md}`、`docs/architecture/{middleware.md,core-architecture.md,scaffold.md}`
- **验收线**：`go test ./router ./apidoc ./scaffold -short -count=1`、`go test ./middleware ./bootstrap -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v`、`go build ./...`、`go vet ./...` 通过；组级 Auth/Guard 应用于组内所有方法、嵌套子组继承、路由级覆盖、外部公开路由保持匿名；生成项目 `/api/me` 无 token 返回 401。
- **回归测试**：`router/group_test.go` 覆盖组级 Auth/AuthOptional/Guard、嵌套继承、路由覆盖、外部匿名与运行时 authFactory 参数；脚手架模板测试与生成项目集成测试覆盖受保护子组 `api.Group("").Auth()` 及运行时 401。
- **验收结果**：2026-12-18 执行 `go build ./...`、`go vet ./...`、`go test ./router ./apidoc ./scaffold -short -count=1`、`go test ./middleware ./bootstrap -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v` 全部通过；生成项目 `/api/me` 无 token 返回 401。
- **状态**：已实现

### T155 生成项目 starter Provider 迁入 `app/providers` 子包（P2）

- **来源**：2026-12-18 使用反馈「样板生成项目时 provider_* 与 middleware_* 放到各自子包，app 根包只保留组装，避免根包混乱」。
- **行为**：starter 的 `app/provider_app.go`/`provider_routes.go`/`provider_events.go`/`provider_cron.go` 迁移为 `app/providers/{app,routes,events,cron}.go`（`package providers`）；根 `app/providers.go` 仅保留 `ServiceProvider` 接口、`providerList(...)`、`Providers` 与 `Commands` 组装，通过 `appproviders` 引用各 Provider；`RouteServiceProvider` 的 `Middleware func() []router.MiddlewareFunc` 由根 `app/middleware.go` 在 `app/providers.go` 注入，避免 `app/providers` 反向依赖根 `app` 包形成循环。`app/middleware.go` 继续作为中间件列表组装（`make middleware` 生成到 `app/middleware/`）；`make provider` 默认 `app/providers/<name>.go` 与 starter 布局统一。同步模板 README/AGENTS、脚手架测试与集成测试（providers/app.go scoped 装配）、架构与手册文档。
- **文件**：`scaffold/templates/app/providers.go.tmpl`、`scaffold/templates/app/middleware.go.tmpl`、`scaffold/templates/app/providers/{app,routes,events,cron}.go.tmpl`、`scaffold/{scaffold_test.go,integration_test.go}`、`scaffold/templates/README.md.tmpl`、`scaffold/agent_assets/default/AGENTS.md.tmpl`、`README.md`、`docs/architecture/scaffold.md`、`docs/manual/{project-structure.md,cli-scaffold.md,cron.md,database.md,factory-seed.md,README.md}`
- **验收线**：生成项目不再包含 app 根 `provider_*.go`，包含 `app/providers/{app,routes,events,cron}.go`（`package providers`）且 `providers.go` 正确引用 `providers.{...}ServiceProvider{...}`；`Middleware` 注入 RouteServiceProvider 后启动/路由/中间件正常；`go test ./scaffold -short -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v`、`go build ./...`、`go vet ./...` 通过。
- **回归测试**：脚手架单测检查新 providers 子包路径、旧根 provider 文件不存在、provider 内容包含 `package providers` 与 scoped Bind；生成项目集成测试 tidy/build/test、serve /api/ping、/openapi.json、/api/me 401 与 SIGTERM。
- **验收结果**：2026-12-18 执行 `go build ./...`、`go vet ./...`、`go test ./scaffold -short -count=1`、`go test ./cmd/internal/axoncli -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v` 全部通过。
- **状态**：已实现

### T156 SQLite 驱动改为 CGO 可选编译（P2）

- **来源**：2026-12-18 使用反馈「默认不编译 SQLite，改成可选的；用户需要就自己开启 CGO」。
- **行为**：`database/gorm.go` 不再无条件导入 `gorm.io/driver/sqlite`；SQLite dialector 拆为 `database/sqlite_cgo.go`（`//go:build cgo`）与 `database/sqlite_nocgo.go`（`//go:build !cgo`，返回 `database: sqlite driver requires cgo...`）。默认 `CGO_ENABLED=0` 构建不包含 `gorm.io/driver/sqlite`/`mattn/go-sqlite3`/`runtime/cgo`，框架与生成项目可纯 Go 交叉编译到 Linux；需要 SQLite 时用户自行开启 `CGO_ENABLED=1`（本机需 C 编译器）或使用 `axon build --cgo`。生成项目默认 `config.toml` 仍保留 SQLite 零配置示例，`go run .` 在本机默认 CGO 下工作；`docs/manual/database.md`、`docs/architecture/database.md`、模板 README/AGENTS 与配置注释同步说明。
- **文件**：`database/gorm.go`、`database/sqlite_cgo.go`、`database/sqlite_nocgo.go`、`database/sqlite_nocgo_test.go`、`scaffold/integration_test.go`、`docs/manual/{database.md,getting-started.md,configuration.md}`、`docs/architecture/database.md`、`README.md`、`scaffold/templates/config.toml.tmpl`、`scaffold/templates/README.md.tmpl`、`scaffold/agent_assets/default/{AGENTS.md,SKILL.md}.tmpl`
- **验收线**：`CGO_ENABLED=0 go build ./...` 通过且 `go list -deps` 不含 `gorm.io/driver/sqlite`/`mattn/go-sqlite3`/`runtime/cgo`；`CGO_ENABLED=0 go test ./database -run '^TestSQLiteRequiresCGO$'` 通过并返回明确错误；`go test ./database ./bootstrap` 在 CGO 开启时通过；生成项目 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build .` 通过且不依赖 SQLite。
- **回归测试**：`database/sqlite_nocgo_test.go` 验证无 CGO 时返回明确错误；生成项目集成测试检查 `CGO_ENABLED=0` 依赖图排除 sqlite、交叉构建 ELF 成功，并保留本机 CGO 下 sqlite migrate/seed/serve smoke。
- **验收结果**：2026-12-18 执行 `CGO_ENABLED=0 go build ./...`、`CGO_ENABLED=0 go test ./database -run '^TestSQLiteRequiresCGO$' -count=1`、`go test ./database ./bootstrap -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v` 全部通过；`CGO_ENABLED=0 go list -deps ./...` 无 sqlite/cgo 依赖。
- **状态**：已实现

### T157 新增 `axon build` 构建命令（P2）

- **来源**：2026-12-18 使用反馈「加一个构建应用命令，最好支持跨平台；默认不编译 SQLite，需要时自行开启 CGO」。
- **行为**：新增框架 CLI `axon build`：在项目根目录（存在 `go.mod` 与 `main.go`）构建可执行文件到 `dist/`；支持当前平台、`--os`/`--arch` 单目标、`--targets os/arch,...` 多目标、`--output` 输出目录、`--tags`、`--ldflags`、`--version`（注入 `-X main.version`）、`--cgo`；默认 `CGO_ENABLED=0`，若环境显式设置 `CGO_ENABLED` 则沿用，`--cgo` 强制 `CGO_ENABLED=1`。当前平台单目标输出 `<app>[.exe]`，交叉或多目标附加 `-<os>-<arch>`（Windows 加 `.exe`）。生成项目 `main.go`（默认与 minimal）增加 `var version = "0.1.0"` 供版本注入；同步 `scripts/verify-release.sh`（框架 CGO=0 build + 生成项目 `axon build --os linux --arch amd64`）与 CLI/模板/架构文档。
- **文件**：`cmd/internal/axoncli/{build.go,build_test.go,cli.go}`、`scaffold/templates/main.go.tmpl`、`scaffold/templates_minimal/main.go.tmpl`、`scaffold/{scaffold_test.go,minimal_test.go,integration_test.go}`、`scripts/verify-release.sh`、`scaffold/templates/README.md.tmpl`、`scaffold/agent_assets/default/{AGENTS.md,SKILL.md}.tmpl`、`README.md`、`docs/manual/{cli-scaffold.md,getting-started.md,configuration.md}`、`docs/architecture/scaffold.md`
- **验收线**：`go test ./cmd/internal/axoncli -count=1` 覆盖当前平台构建与 `--version` 注入、Linux/Windows 交叉构建与 ELF/MZ 头、`--cgo` 切换、参数校验；`go test ./scaffold -short -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v`、`go build ./...`、`go vet ./...` 通过；生成项目 `CGO_ENABLED=0` 交叉编译到 linux/amd64 可产出 ELF。
- **回归测试**：`cmd/internal/axoncli/build_test.go` 覆盖 `axon build` 各参数与 build info 中 GOOS/GOARCH/CGO_ENABLED；`scaffold` 模板测试断言默认/minimal main 的版本变量；生成项目集成测试验证无 CGO 交叉构建与 sqlite 排除。
- **验收结果**：2026-12-18 执行 `go build ./...`、`go vet ./...`、`go test ./cmd/internal/axoncli ./database ./bootstrap ./scaffold -short -count=1`、`CGO_ENABLED=0 go build ./...`、`CGO_ENABLED=0 go test ./database -run '^TestSQLiteRequiresCGO$' -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v`、`go test ./scaffold -run '^TestGeneratedMinimalProjectBuilds$' -count=1 -v` 全部通过；`CGO_ENABLED=0 go list -deps ./...` 无 sqlite/cgo 依赖；生成项目 CGO_ENABLED=0 linux/amd64 交叉构建产出 ELF。
- **状态**：已实现

### T158 修复 daily 日志跨天/重启不轮转（P2）

- **来源**：2026-12-18 使用反馈「检查 daily 模式是不是每天自动创建日志，而不是只创建一个文件、第二天不会自动创建对应的日志」。
- **行为**：`RotateWriter` 新增本地自然日跟踪；`Write` 写入前检查日期变化并调用 `lumberjack.Rotate()`，午夜定时器复用同一幂等检查；创建 writer 时读取已有活动文件 mtime，若属于更早自然日，则在下一次写入前归档并新建当前文件（覆盖进程跨午夜、跨天停机后重启等场景）。保持现有语义：活动文件仍为配置的 `path`，旧文件归档为带时间戳备份（`compress` 时压缩），按大小轮转策略叠加；新增 `newRotateWriterWithClock` 供确定性测试。
- **文件**：`logger/rotate.go`、`logger/logger_test.go`、`docs/architecture/logger.md`、`docs/manual/configuration.md`、`docs/architecture/framework-overview.md`、`docs/project/tasks.md`、`docs/README.md`
- **验收线**：`go test -race ./logger -count=1` 通过；同日多次写入不产生额外文件；跨日首次写入、重启次日首次写入都会归档旧文件并新建当天的活动日志；午夜回调幂等；`go build ./...`、`go vet ./...` 通过。
- **回归测试**：`logger/logger_test.go` 新增 `TestDailyRotationOnDateChange` 与 `TestDailyRotationAfterRestartNextDay`，覆盖同日不分割、跨日写入归档、午夜回调幂等与次日重启归档；保留既有 `TestRotate` 的 size rotation/goroutine stop 测试。
- **验收结果**：2026-12-18 执行 `go test -race ./logger -count=1`、`go test ./bootstrap ./config ./scaffold -short -count=1`、`go build ./...`、`go vet ./...`、`git diff --check` 全部通过；`TestDailyRotationOnDateChange`/`TestDailyRotationAfterRestartNextDay` 覆盖跨日与重启次日轮转。
- **状态**：已实现

### T159 修复 `axon build --version` 旧模板静默失效（P2）

- **来源**：2026-12-18 使用反馈「注入 version 好像不生效，发现项目 main.go 仍是旧模板的字面量版本号；已按 v0.2.9 模板改为 `var version = "0.1.0"` 并传给 bootstrap.Options.Version」。
- **行为**：`axon build --version` 在构建前解析项目根目录 package main 的 `.go` 源码，要求存在可注入的 string 变量 `var version = "..."`（或 `var version string`）且被实际引用；缺失（v0.2.9 之前模板的字面量 `Version: "0.1.0"`）、类型非 string、初始化非字符串字面量、变量未被使用时直接返回带修复指引的错误，且不创建 `dist/`；不传 `--version` 时旧项目仍可正常构建。当前默认/minimal 模板已内置该变量；文档补充旧项目迁移说明与模板 README 提示。
- **文件**：`cmd/internal/axoncli/{build.go,build_test.go}`、`scaffold/integration_test.go`、`docs/manual/cli-scaffold.md`、`scaffold/templates/README.md.tmpl`、`docs/project/tasks.md`、`docs/README.md`
- **验收线**：`go test ./cmd/internal/axoncli -run 'TestBuildCommand' -count=1` 覆盖旧模板 `--version` 报错且不产生产物、变量未使用报错、正常模板注入并运行二进制输出注入版本；`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v` 中生成项目 `go build -ldflags "-X main.version=9.9.9"` 后 `version` 子命令输出 `demo version 9.9.9`；`go build ./...`、`go vet ./...` 通过。
- **回归测试**：`cmd/internal/axoncli/build_test.go` 新增 `TestBuildCommandVersionRequiresInjectableVar`、`TestBuildCommandVersionRequiresUsage`；`scaffold/integration_test.go` 新增生成项目 version 命令注入断言。
- **验收结果**：2026-12-18 执行 `go test ./cmd/internal/axoncli -run 'TestBuildCommand' -count=1`、`go test ./scaffold -short -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$' -count=1 -v`、`go build ./...`、`go vet ./...`、`git diff --check` 全部通过；生成项目注入测试输出 `demo version 9.9.9`。
- **状态**：已实现

### T160 补全生成项目默认 `.gitignore`（P2）

- **来源**：2026-12-18 使用反馈「new 项目的时候 git 默认忽略文件没有吧，是不是也要创建好」。
- **行为**：默认模板与 minimal 模板原本已生成 `.gitignore`，但仅包含 `/storage/` 与 `.env` 两条；本次补全为：`/dist/`、`/bin/`、二进制/测试覆盖率（`*.exe`/`*.dll`/`*.so`/`*.dylib`/`*.test`/`*.out`）、`/storage/`、`*.log`、`.env`/`.env.*`（用 `!.env.example` 保留示例文件可提交）、`/vendor/`、`go.work`/`go.work.sum`、IDE/OS 文件（`.idea/`、`.vscode/`、`*.swp`、`.DS_Store`、`Thumbs.db`）。生成项目 README、项目结构手册与脚手架架构文档同步说明。
- **文件**：`scaffold/templates/dot-gitignore.tmpl`、`scaffold/templates_minimal/dot-gitignore.tmpl`、`scaffold/scaffold_test.go`、`scaffold/minimal_test.go`、`scaffold/templates/README.md.tmpl`、`scaffold/templates_minimal/README.md.tmpl`、`docs/manual/project-structure.md`、`docs/architecture/scaffold.md`、`docs/project/tasks.md`、`docs/README.md`
- **验收线**：`go test ./scaffold -run 'TestGenerate|TestGenerateMinimalTemplate' -count=1 -v` 通过；对生成项目 `git init` 后 `git check-ignore` 验证 `.env`、`.env.local`、`storage/app.db`、`dist/demo`、`bin/demo`、二进制/测试/覆盖率、IDE/OS、`go.work` 被忽略，而 `.env.example`、`main.go`、`config.toml`、`.axon.json` 不被忽略（测试在无 git 环境自动跳过 git 行为校验）。
- **回归测试**：`scaffold/scaffold_test.go` 新增 `assertGeneratedGitignore`，`TestGenerate` 与 `TestGenerateMinimalTemplate` 共同调用。
- **验收结果**：2026-12-18 执行 `go test ./scaffold -run 'TestGenerate|TestGenerateMinimalTemplate' -count=1`（含 `git init` + `git check-ignore` 行为断言）、`go test ./cmd/internal/axoncli -count=1`、`go build ./...`、`go vet ./...`、`git diff --check` 全部通过。
- **状态**：已实现

### T161 美化为 GitHub 展示优化的框架根 README（P2）

- **来源**：2026-12-18 使用反馈「readme 格式美化，重新写下文档吧；指的是框架项目根 README，用来在 GitHub 上显示」。
- **行为**：重写根 `README.md`：增加 shields 徽章、目录导航、特性概览表、环境要求、CLI 安装（发布版/源码本地构建）、模块依赖接入、快速开始（初始化、验证接口、构建）、生成项目结构树、`axon build` 与多实例部署、配置说明、框架/项目 CLI 命令表、文档地图、框架仓库验证与许可证；同步 SQLite/CGO 可选、`--version` 预检、生成项目 `.gitignore`、路由组 `Auth/Guard` 继承与可选驱动标签等当前行为。生成项目 README 模板保持原结构，仅保留 T159/T160 的小幅说明更新。
- **文件**：`README.md`、`docs/project/tasks.md`、`docs/README.md`
- **验收线**：根 README 所有相对链接均指向存在的文件；Markdown 结构无损坏；`git diff --check` 通过；`go test ./scaffold -run 'TestFrameworkDependencyResolution|TestGenerate$|TestGenerateMinimalTemplate' -count=1` 通过。
- **回归测试**：文档改动不影响编译；生成项目模板单测在恢复 T161 无关的模板重写后重新执行通过。
- **验收结果**：2026-12-18 执行相对链接存在性检查、`go test ./scaffold -run 'TestFrameworkDependencyResolution|TestGenerate$|TestGenerateMinimalTemplate' -count=1`、`git diff --check` 全部通过。
- **状态**：已实现

### T162 模板配置改用短名占位符与 `${VAR:-default}`（P2）

- **来源**：2026-12-18 使用反馈「用短名吧，这样更直观；占位符由用户自己定义、自己写 env 更好理解，注释掉的配置不好理解」。
- **行为**：
  - `config/internal/load` 占位符语法扩展为 `${VAR:-default}` 与 `${VAR}`：非空环境变量优先；`${VAR:-default}` 在变量未设置或为空时使用默认值；`${VAR}` 未设置/为空仍展开为空；默认值支持除 `}` 外的任意字符；普通 `$`/`$VAR` 仍原样保留；`.env` 仍在 Load 期间临时注入、进程环境优先。
  - 默认与 minimal 模板的 `config.toml` 改为短名占位符并保留默认值（`APP_ENV`、`SERVER_HOST`、`SERVER_PORT`、`DB_DRIVER`、`DB_HOST`、`DB_PORT`、`DB_USERNAME`、`DB_PASSWORD`、`REDIS_ADDR`、`JWT_SECRET`、`LOG_LEVEL` 等）；`[database.connections.main]` 补全 host/port/username/password/连接池字段并默认带占位符，切换 MySQL/PostgreSQL 可仅改 `.env`。`DB_PORT` 默认 `0`（沿用 mysql 3306 / postgres 5432 驱动默认），`DB_LOG_LEVEL` 默认空（继承 `log.gorm_level`）；NSQ `nsqd`/`lookupd` 使用逗号分隔字符串占位符。额外连接/存储盘/JWT guard/业务段 map 仍要求先在 TOML 声明表和目标字段。生成项目 `.env` 写 `APP_KEY`/`JWT_SECRET`，`.env.example` 列出全部推荐短名并注明兼容自动 `AXON_*` 映射；minimal 模板移除未接线的 `APP_NAME` 占位符。
  - `key:generate` 读取解析后的 `--config` 路径（默认 `config.toml`），按 `app.key` 与默认 guard secret 的活跃 `${VAR}` 占位符输出同名变量（默认 `APP_KEY`/`JWT_SECRET`，支持自定义占位符名；注释占位符被忽略，混合占位符同时输出，旧模板沿用 `AXON_*` 名称）；配置不可读/无法解析/无占位符时回退 `AXON_APP_KEY`/`AXON_JWT_GUARDS_DEFAULT_SECRET`（经 Viper 自动映射仍可覆盖）。`app.key` 缺失错误提示兼容旧模板 `AXON_APP_KEY`。自动 `AXON_*` 兼容层保持不变。
  - 同步生成项目 README/AGENTS/SKILL、根 README、配置/鉴权/加解密/排错/架构文档。
- **文件**：`config/internal/load/load.go`、`config/config_test.go`、`bootstrap/internal/cli/{root.go,keygen.go,run_test.go}`、`bootstrap/internal/assemble/cipher_cookie.go`、`scaffold/templates/{config.toml.tmpl,dot-env.example.tmpl,dot-env.tmpl,README.md.tmpl,config/payment.go.tmpl}`、`scaffold/templates_minimal/{config.toml.tmpl,dot-env.example.tmpl,README.md.tmpl}`、`scaffold/agent_assets/default/AGENTS.md.tmpl`、`scaffold/agent_assets/minimal/{AGENTS.md,SKILL.md}.tmpl`、`scaffold/{scaffold_test.go,minimal_test.go,integration_test.go,integration_minimal_test.go}`、`README.md`、`docs/manual/{README.md,configuration.md,getting-started.md,auth.md,crypt.md,bootstrap-config.md,cli-scaffold.md}`、`docs/architecture/{config-system.md,framework-overview.md,auth.md,crypt.md,core-architecture.md}`、`docs/project/tasks.md`、`docs/README.md`
- **验收线**：`go test ./config ./bootstrap/... ./cmd/internal/axoncli ./scaffold -short -count=1` 通过；生成项目 `config.Load` 默认值正确（含 `DB_PORT=0`、`DB_LOG_LEVEL=""`、`APP_KEY` 来自 `.env`）且短名变量可覆盖；`key:generate` 覆盖新/旧/注释/混合/自定义占位符、`--config` 路径与无配置回退；生成默认/minimal 项目集成测试隔离宿主 `AXON_*` 后通过；`go build ./...`、`go vet ./...`、`git diff --check` 通过。
- **回归测试**：`TestExpandEnvPlaceholderDefaultsAndShortNames` 覆盖 `${VAR:-default}` 的未设置/为空/已设置与类型转换（int/bool/slice），`TestExpandEnvPlaceholderEdgeCases` 覆盖 `${UNSET}`/`${UNSET:-}`/默认值含 `:-`，普通 `$`/`$VAR` 保留由既有 `TestExpandEnvPreservesLiteralDollar` 与 `TestEnvOverrideLiteralAndDurationPlaceholder` 覆盖；`TestGeneratedConfigShortEnvPlaceholders` 覆盖生成模板默认值（含 trusted proxies 元素、app.key、DB port/log level 默认）与短名 env 覆盖；`TestKeygenCmd*` 覆盖无配置回退、短/旧/注释/混合/自定义占位符与 `--config`；生成项目集成测试隔离宿主环境后使用短名 env 启动/迁移/seed。
- **验收结果**：2026-12-18 执行 `go test ./config ./bootstrap/... ./cmd/internal/axoncli ./scaffold -short -count=1`、`go test ./scaffold -run '^TestGeneratedProjectBuilds$|^TestGeneratedMinimalProjectBuilds$' -count=1 -v`、`go build ./...`、`go vet ./...`、`git diff --check` 全部通过；评审整改后生成项目默认值（`DB_PORT=0`、`DB_LOG_LEVEL=""`、`APP_KEY` 来自 `.env`、trusted proxies/app key 断言）与短名 env 覆盖通过，`key:generate` 新/旧/注释/混合/自定义占位符及 `--config` 路径均验证通过，集成测试已隔离宿主 `AXON_*` 环境变量。
- **状态**：已实现
