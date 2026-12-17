# 全能力逐项审查、整体链路复核与修复快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联代码:`app.go`、`bootstrap/`、`config/`、`router/`、`middleware/`、`auth/`、`crypt/`、`validate/`、`captcha/`、`websocket/`、`database/`、`cache/`、`redis/`、`lock/`、`factory/`、`seed/`、`queue/`、`event/`、`notification/`、`cron/`、`mail/`、`sms/`、`filesystem/`、`httpclient/`、`i18n/`、`view/`、`vite/`、`testutil/`、`scaffold/`、`logger/`、`tracing/`、`cookie/`、`csrf/`、`session/`
> 契约:[framework-overview.md](../../architecture/framework-overview.md)、[core-architecture.md](../../architecture/core-architecture.md)
> 取代:无|被取代:无

> 快照只读:本文件记录本轮审查基线、逐功能清单、修复项、整体链路复核与验收证据,不回写历史结论。

## 1. 基线与方法

- 审查日期:2026-12-17;代码基线:`bdcc96a`(工作树改动前)。
- 基线验证:`go build ./...`、`go vet ./...`、`go test ./...` 全绿(246 个 Go 文件,72 个测试文件);修复后 263 个 Go 文件(新增 17 个回归测试文件),89 个测试文件。
- 方法:
  1. 按能力拆 6 个只读审查切片(核心/引导/可观测性、HTTP/中间件/会话/Cookie/CSRF、鉴权/加解密/校验/验证码/WebSocket、数据/缓存/锁/工厂/填充、队列/事件/通知/定时/邮件/短信、基础设施/渲染/测试/脚手架),逐项核对代码、测试与 `docs/architecture/*.md`/`docs/manual/*.md`;
  2. 汇总并按「可复现、影响稳定性/可用性/安全」筛选真实缺陷(排除风格与推测);
  3. 统一修复并补边界回归测试;
  4. 做整体链路复核:装配→请求→中间件→鉴权→数据→异步→关闭,以及脚手架生成→编译→迁移→启动→探测→优雅退出;
  5. 全量 `go build/vet/test` + 修改包 `-race` + 生成项目端到端冒烟。

## 2. 完整审查清单(逐功能)

| # | 能力 / 包 | 审查要点 | 结论与处理 |
|---|---|---|---|
| 1 | 组合根 `app.go` + `support/` | 字段/访问器/setter、Identity、KV 键 | 通过;无缺陷 |
| 2 | 配置 `config/` | 默认值/TOML/env/`.env`、`${VAR}` 展开、生产日志 preset、JWT 简写 | 发现:`jwt.secret` 未注册默认值导致 `AXON_JWT_SECRET` 不可见;已修复并补测 |
| 3 | 引导 `bootstrap/` | 生命周期、装配顺序、close hook、失败清理、Provider 覆盖、速率限制顺序、serve/关闭 | 发现:DB/Redis 校验失败及 Provider 覆盖时资源泄漏;Provider 覆盖未传导到 dispatcher/notifier/session;iP 限流在 CSRF 之后;已修复并补测 |
| 4 | CLI/命令 `bootstrap/run.go`、`keygen.go`、`migrate.go`、`routes.go`、`seed.go` | 惰性 boot、命令清理、迁移生产保护、key 输出 | 发现:`key:generate` 输出 TOML dotted key 无法直接用于生成项目;改为 `.env` 兼容输出并补测;其余通过 |
| 5 | 日志 `logger/` | Init/Sync/Rotate/Mask/gorm/gin | 发现:`Mask` 误伤 `design`/`assign` 与雪花 ID,且漏掉 `access_key`/`secret_key`/`api-key`/header 凭据;已修复并补测 |
| 6 | 追踪 `tracing/` | Init/Shutdown 并发、gorm/http/queue 埋点、panic | 通过;无新增缺陷(既有修复保持) |
| 7 | 路由 `router/` | Context 池、链顺序、Body 上限、路由元数据、URL 生成 | 发现:maxBody 守卫位于全局中间件之后,全局中间件可先读超大 body;`ToAbsolute` 忽略请求 URL scheme;已修复并补测 |
| 8 | 中间件 `middleware/` | AccessLog/Recovery/RequestID/CORS/BodyLimit/Lang/Session/CSRF/RateLimit/Auth | 发现:限流在 CSRF/Session 之后且信任伪造 XFF;Session cookie 在响应写出后更新且并发轮换会复活旧 cookie;已修复并补测 |
| 9 | 会话 `session/` | 合并并发、TTL、Regenerate/Destroy、cookie 同步、失效会话 | 发现:并发请求加载旧 session 时回写旧 cookie/清除新 cookie;已修复(首次响应写出前校验并同步,失效时不产生删除头覆盖新 cookie)并补测 |
| 10 | CSRF `csrf/` + `middleware/csrf.go` | 一次性 token、绑定 session ID、安全方法、Bearer/NoCSRF 豁免 | 通过;与 Session 集成回归通过 |
| 11 | Cookie `cookie/` | 签名/加密、属性默认值、删除、SameSite 约束 | 发现:per-call 选项可产生 `SameSite=None` 无 `Secure`;已修复并补测 |
| 12 | 鉴权 `auth/` | JWT 算法/声明/刷新轮换/撤销、RBAC/Policy、多 guard、简写配置 | 发现:顶层 `jwt.secret` 简写在 `jwt.default != default` 时建错 guard;已修复并补测 |
| 13 | 加解密 `crypt/` | AES-GCM/版本轮换/HMAC/Hash/Encrypted/随机数 | 发现:`DecryptBytes` 不支持 previous key;`VerifyHash` 参数上限过大;负数随机长度 panic;已修复并补测 |
| 14 | 校验 `validate/` | Struct/自定义规则/翻译/并发 | 发现:校验 panic 泄漏读锁导致后续 Register 死锁;重注册规则后类型缓存仍用旧函数;已修复并补测 |
| 15 | 验证码 `captcha/` | image/behavior、一次性消费、并发 | 通过;无缺陷 |
| 16 | WebSocket `websocket/` | hub/room/user/bus/子协议鉴权/连接生命周期 | 发现:`SendToRoom("")`/`Join(c,"")` 触发全员广播;已修复并补测;`SendToUser` 仅按 UserID 的边界已写入架构文档 |
| 17 | 数据库 `database/` | GORM 懒连接、多源、事务、Repository、Model/雪花、迁移 | 发现:`NewGorm` 自动 Ping 破坏懒连接与 `Validate(ctx)` 取消;雪花 ID 无时钟回拨保护;已修复 |
| 18 | 缓存 `cache/` | memory/redis/ristretto/database、TTL、原子锁、损坏值 | 发现:memory sweep 每写 O(n);ristretto 恒定 cost=1 与负 TTL 拒绝;损坏 payload 的 `Get` 不清理导致 `Has` 永久为真;已修复并补测 |
| 19 | 分布式锁 `lock/` | owner 校验、心跳、panic 释放、键空间 | 发现:锁 key 与普通 cache 键同空间互相覆盖;已加 `axon:lock:` 命名空间并补测 |
| 20 | 工厂/填充 `factory/` `seed/` | 状态/覆盖/确定性/注册顺序/--only | 通过;无缺陷 |
| 21 | 队列 `queue/` | 接口/重试/DLQ/延迟/6 驱动/关闭 | 发现:Redis 空 topic 不落默认 stream、NOGROUP/错误忙等、相同延迟消息 ZSET 合并、nil message panic;NSQ broker MaxAttempts 丢弃且未等 handler;RocketMQ 回调 ctx 遮蔽且未等 in-flight;RabbitMQ 忽略 ctx/nil;memory 重试满通道静默丢弃/未等 handler;已修复并补测 |
| 22 | 事件 `event/` | Dispatcher/WorkerPool/队列桥/上下文/错误处理 | 发现:`WithPoolSize` 泄漏默认 100 worker;`EmitAsync` 继承已取消请求 ctx;`WithErrorHandler(nil)` panic;panic 未写统一日志;未知类型未记日志;已修复并补测 |
| 23 | 通知 `notification/` | 多通道失败隔离、异步去重头、依赖覆盖 | 代码通过;新增 `Rebind` 并在 bootstrap 末尾应用 Provider 覆盖(未覆盖自定义 notifier) |
| 24 | 定时 `cron/` | 注册/启停/锁/panic/超时 | 发现:`Stop` 持锁等待可与任务内 `Running()` 死锁;已修复(释放锁后再等待) |
| 25 | 邮件 `mail/` | SMTP/云驱动、附件/内联/超时/生产拒绝 | 代码通过;修正手册附件示例字段错误 |
| 26 | 短信 `sms/` | 4 驱动、参数归一、签名、生产拒绝 | 发现:阿里云客户端无 HTTP 超时;已补齐连接/读取超时;修正签名优先级/字段/错误文案文档 |
| 27 | 文件存储 `filesystem/` | local 越界/符号链接、云驱动 URL/分页/ACL/签名 | 发现:local 可经符号链接逃逸根目录;S3/COS/memory URL 双 scheme;S3 ACL 文档与实现矛盾;已修复逃逸与 URL,文档对齐 S3 ACL 显式不支持 |
| 28 | HTTP 客户端 `httpclient/` | 超时/重试/回放/脱敏/ctx | 发现:敏感 query 键(access_key/secret_key/api-key)脱敏遗漏;随 `logger.Mask` 修复并补测;其余通过 |
| 29 | 本地化 `i18n/` | 加载/协商/回退/模板/复数 | 发现:请求语言缺失时丢弃默认语言回退;已修复并补测;模板缺参 `<no value>` 行为已写入手册 |
| 30 | 视图/Vite `view/` `vite/` | 模板/布局/自动转义/manifest/dev tags | 代码通过;手册 `build_dir`/`hot_file` 路径与实现对齐 |
| 31 | 测试辅助 `testutil/` | App/Request/Response/TestDB/并发 | 代码通过;手册移除不存在的 `AssertData`/query/cookie 断言描述 |
| 32 | 脚手架 `scaffold/`、`cmd/` | 生成、make 18 类、命名、覆盖、模板可编译 | 发现:接受 `_` 开头名称生成 Go 忽略文件/空类型名;重复 make/new 静默覆盖用户文件与轮换 `.env`;README 模板死引用;已修复并补测 |
| 33 | 文档一致性 `docs/` | 架构/手册与实现契约 | 修正认证、加解密、WebSocket、存储、限流/中间件顺序、事件、队列、HTTP 错误码、会话序列化、锁 API、测试/视图/存储手册等 20+ 处漂移 |

## 3. 本轮修复明细(按领域)

### 3.1 核心/引导/配置

| 问题 | 修复位置 |
|---|---|
| `AXON_JWT_SECRET` 无法覆盖配置(叶键未注册默认值) | `config/defaults.go` 增加 `jwt.secret` 默认值 |
| `jwt.secret` 简写忽略 `jwt.default` 守卫名 | `auth/registry.go` 先解析默认 guard 再建简写 guard |
| DB/Redis 校验失败或 Provider 覆盖时连接池泄漏 | `bootstrap/bootstrap.go` 先写入 app 再 Validate/Ping;close hook 同时关闭内置实例与覆盖实例(DB/Redis/cache/httpclient/queue/dispatcher/cron/ws) |
| Provider `SetQueue/SetMailer/SetSMS/SetWebSocket/SetSession` 对内置消费者无效 | 新增 `notification.Notifier.Rebind`、`event.Dispatcher.SetQueue`、`middleware.SessionProvider`;bootstrap 在 Provider 之后重绑(保留自定义实例) |
| ip 限流晚于 Session/CSRF 与业务全局中间件 | 限流构造移入 `assemble` 并在 Session/CSRF 之前 `r.Use`;user/ip+user 保持 post-auth |
| `key:generate` 输出无法直接粘贴到生成项目 | 输出 `.env` 兼容的 `AXON_APP_KEY` / `AXON_JWT_GUARDS_DEFAULT_SECRET`;同步测试与文档 |

### 3.2 HTTP / 会话 / 安全

| 问题 | 修复位置 |
|---|---|
| maxBody 守卫在全局中间件之后 | `router/router.go` 将守卫前移到 mountContext/NoCSRF 标记之后、全局中间件之前 |
| 限流信任伪造的 XFF 左值 | `middleware/ratelimit.go` 在 `trust_proxy=true` 时使用 Gin `ClientIP()`(受 `server.trusted_proxies` 约束、右向左解析),否则用 RemoteAddr |
| 会话并发轮换/销毁被在途旧 cookie 覆盖 | `session/manager.go` 仅对新会话预写 cookie;新增 `SyncCookie` 在首次响应写出前校验;失效会话不写删除头;`middleware/session.go` 包装 ResponseWriter 在 Write/WriteHeader/WriteString/Flush 前同步 |
| Cookie `SameSite=None` 可绕过 `Secure` | `cookie/cookie.go` 在最终选项解析后校验 |
| `URLGenerator.ToAbsolute` 忽略请求 scheme | `router/url.go` 优先 `req.URL.Scheme` |
| WebSocket 空房间广播 | `websocket/manager.go` 拒绝空 room 的 Join/SendToRoom |
| 日志脱敏边界/键覆盖 | `logger/gin.go` 键边界锚定、新增凭据键、header 脱敏、最大数字段扫描(不破坏雪花 ID) |

### 3.3 数据 / 缓存 / 加解密 / 校验

| 问题 | 修复位置 |
|---|---|
| `NewGorm` 自动 Ping 破坏懒连接 | `database/gorm.go` 增加 `DisableAutomaticPing: true`,由 `Manager.Validate(ctx)` 负责可取消 Ping |
| 雪花 ID 时钟回拨重复/倒退 | `database/model.go` 记录 `lastSnowID`,保证严格递增 |
| memory cache 每次写 O(n) sweep | `cache/memory.go` 每 256 次写才 sweep |
| ristretto 成本恒定 1 / 负 TTL 拒绝 | `cache/ristretto.go` 按值估算字节成本(`valueCost`),统一 `normalizeTTL` |
| 损坏缓存项 `Get` 后仍 `Has=true` | `cache/database.go`/`cache/redis.go` 解码失败时删除坏项 |
| 锁 key 与业务 cache key 冲突 | `lock/lock.go` 增加 `axon:lock:` 命名空间 |
| `DecryptBytes` 不支持 previous key;`VerifyHash` 参数上限;负数随机长度 panic | `crypt/cipher.go` 共用候选密钥回退;收紧 argon2 参数上限(`m≤256MiB,t≤10,p≤16`);随机函数校验 `n>=0` |
| validate panic 泄漏 RLock / 重注册旧规则缓存 | `validate/validate.go` defer 解锁并 recover 为 invalid 错误;重注册时重建底层 validator 并重放全部自定义规则 |

### 3.4 异步 / 通信

| 问题 | 修复位置 |
|---|---|
| event 默认 worker pool 泄漏/异步 ctx 已取消/`onError=nil` panic/panic 未落日志 | `event/dispatcher.go` 按配置建池;`context.WithoutCancel`;nil 保护;recover 写统一日志 |
| 未知事件类型无日志 | `event/queue_bridge.go` 在解码/未知类型时记录 error 后返回(仍重试→DLQ) |
| NSQ 消息丢弃/未等 handler/ID 丢失 | `queue/nsq.go` broker `MaxAttempts=0`;停止后等待 `StopChan`;有元数据即封装 envelope |
| Redis 忙等/默认 stream/延迟消息合并/nil | `queue/redis.go` NOGROUP 重建+错误退避日志;空 topic 落默认 stream;延迟成员加入唯一 token;nil 校验 |
| RocketMQ ctx 遮蔽/未等回调/in-flight 关闭 | `queue/rocketmq.go` 使用外层 ctx,WaitGroup + stopping 标记并在 Shutdown 后等待;nil 校验 |
| RabbitMQ 忽略 ctx/nil | `queue/rabbitmq.go` 校验 nil、`ctx.Err()`、`PublishWithContext` |
| memory 重试满通道丢弃/未等待 handler | `queue/memory.go` 每消费者本地 pending 队列保存重试;WaitGroup 等待退出;nil 校验 |
| cron Stop 与任务内 Running 死锁 | `cron/scheduler.go` 释放 `lifeMu` 后再等待 cron 停止 |
| 阿里云短信无 HTTP 超时 | `sms/aliyun.go` 设置连接 10s/读取 30s |

### 3.5 存储 / 本地化 / 脚手架

| 问题 | 修复位置 |
|---|---|
| local 符号链接逃逸根目录 | `filesystem/local.go` 逐段 `Lstat`+`EvalSymlinks` 校验根内,读写删复制移动共用 |
| 云盘 domain 带 scheme 双 `https://` | `filesystem/{s3,cos,memory,kodo}.go` 复用 `normalizeDomain` |
| i18n 丢弃默认语言回退 | `i18n/i18n.go` `MessageNotFoundErr` 时返回已生成的默认语言文本 |
| `make` 接受 `_` 开头名称/覆盖已有文件;`new` 覆盖非空目录 | `scaffold/make.go` 名称正则与目标存在检查;`scaffold/scaffold.go` 非空目录检查 |
| 模板 README/crypto 注释死引用 | 更新 `scaffold/templates/README.md.tmpl`、`examples/crypto.go.tmpl` |

### 3.6 文档对齐

同步更新 `docs/architecture/{auth,cache,captcha,core-architecture,cron,crypt,database,event,framework-overview,lock,middleware,scaffold,session,sms,storage,websocket}.md` 与 `docs/manual/{auth,bootstrap-config,cache-redis-lock,cli-scaffold,crypt,database,event,http,i18n,mail,queue,session,sms,storage,testing,view-vite}.md`,涵盖函数签名、错误码、字段名、配置路径、中间件顺序、限流信任代理、锁返回语义、会话序列化、事件语义、SMS/邮件示例、S3 ACL/UploadURL、Vite 相对路径等。

## 4. 整体链路审查

### 4.1 装配与关闭链路

- `Bootstrap`:reset → config.Load → Configure → 生产日志 preset → validateConfig → logger Init → gin 日志桥 → ID 策略/雪花节点/DB env → tracing.Init → createRouter(AccessLog→Recovery→RequestID→[Tracing]→CORS→BodyLimit→Lang) → assemble → registerProbes → Providers → tracing 补埋点 → 重绑默认 dispatcher/notifier → finalizeRouter(auth 工厂/user 限流/ws/i18n/validator/服务注入/健康路由) → validateRoutes → success。
- 失败路径:自 `logger.Init` 之后 defer 执行 `crypt.SetDefault(nil)` + `RunCloseHooks()`(LIFO,消费式) + `logger.Sync()`;DB 在校验前写入 app,Redis 在 Ping 前写入 app,失败时对应连接池可被关闭;多连接部分成功场景由同一 hook 关闭。
- 资源覆盖:`SetDatabase/SetRedis/SetCache/SetHTTPClient/SetQueue/SetEventDispatcher/SetCron/SetWebSocket` 覆盖后,内置实例与覆盖实例都被 close hook 关闭;依赖内置消费者重绑定到最终实例(`SetCache` 例外:已构造的 JWT/session/captcha/cron 不重绑,需使用 `Options.Cache`,已写入手册)。
- serve 关闭:SIGINT/SIGTERM 先 `srv.Shutdown`(等待在途请求或超时),再 close hooks(ws→notification?→cron→queue→httpclient→dispatcher→redis/db 等 LIFO)与 `logger.Sync`;`cleanupOnce` 覆盖信号与 ListenAndServe 错误两条路径。

### 4.2 请求链路

`serve staticHandler(public/)` → `Router.Handler`(MethodOverride 预路由;已知 ContentLength 超限跳过预路由解析,由链内守卫 413;否则按 maxBody 包装 MaxBytesReader) → gin → mountContext(池化) → NoCSRF 标记 → maxBody 守卫 → AccessLog → Recovery → RequestID → [Tracing] → CORS → BodyLimit → Lang → RateLimit(ip, 位于 Session/CSRF 之前) → Session(响应写出前 SyncCookie) → CSRF → 业务全局 → Group → Route → Auth → Perm → RateLimit(user/ip+user) → Handler;未匹配路由走 NoRoute 同一全局链;健康检查为 Raw 路由绕过全局链。

- 验证:CSRF-invalid POST 仍计入 IP 限流且被限流请求不创建 session;预路由与全局中间件不再先读取超大已知长度 body;会话并发 Regenerate 后在途旧请求不会把旧 cookie 写回或清除新 cookie(token 轮换后 `/get` 仍返回数据)。
- Provider 覆盖:`SetSession` 覆盖后请求侧 Session 中间件即时使用新 manager(通过 getter);`SetQueue/SetMailer/SetSMS/SetWebSocket` 覆盖后 `Notifier`/`EventDispatcher` 使用最终实例(回归测试验证自定义 mailer 被调用)。

### 4.3 跨能力链路

- 鉴权→权限→Policy:JWT guard 校验/签发/刷新轮换/撤销隔离保持;`Context.Can` Policy 优先、RBAC 回退;`Require` 单请求去重。
- 队列→事件→通知→追踪:queue 重试/DLQ/延迟(unique member)与 tracing 包装链路保持;事件桥未知类型先落日志再经队列重试/DLQ;通知多通道失败隔离与 `axon:notified` 去重保持;异步事件剥离请求取消保留 trace/id value。
- 缓存→会话/验证码/权限/锁/限流:缓存损坏项清理、锁命名空间、session cookie 同步均经回归测试;限流 ip 维度使用 Gin 可信代理配置。
- 存储/HTTP/本地化:local 路径解析防符号链接逃逸;httpclient 错误与日志脱敏覆盖常见凭据参数;云盘 URL 单 scheme;S3 ACL 显式报错;HTTP 客户端超时/重试保持。
- 可观测性:logger Mask 不误伤非敏感键/长数字 ID;gorm/gin/queue/httpclient 日志脱敏无条件开启;tracing shutdown 与 close hook 顺序保持。

### 4.4 脚手架端到端复核

在 `/tmp` 重新生成 `example.com/demo` 并替换本地 replace 后执行:

- `go mod tidy && go build ./...`:通过;`go test ./...`:通过(生成项目)。
- `go run . migrate` / `go run . seed`:成功;`go run . routes:list`:列出 `/`、`/prefs`、`/api/ping`、`/api/me`、`/api/echo`、`/ws`、`/healthz`、`/readyz`。
- 启动 release 构建(端口 18091):`/healthz` 200、`/readyz` 200、`/` 200、`/robots.txt` 200、`/api/ping` 成功信封、`/api/me` 无 token 401、`token:issue` 签发后 Bearer 访问 200(返回 `UserID=u1/Roles=[admin]/Guard=default`)、`/prefs` GET 200、POST 无 CSRF 403、带 `_csrf` 303、`/api/echo` 错误字段 422/合法 200;SIGTERM 后 `cron: scheduler stopped` 且进程退出码 0。
- 生成器安全:`make handler Backup` 首次成功、二次返回 `already exists (refusing to overwrite)` 且原文件未变;`make handler _user` 拒绝;`Generate` 拒绝非空目录且不改动既有文件。

## 5. 验收命令与结果

| 验收项 | 命令 / 场景 | 结果 |
|---|---|---|
| 构建 | `go build ./...` | 通过 |
| 静态检查 | `go vet ./...` | 通过 |
| 全量单测 | `go test ./...` | 通过(全部包;含新增 17 个回归测试文件/用例) |
| 竞态(修改包) | `go test -race ./config ./auth ./cache ./cookie ./cron ./crypt ./database ./event ./filesystem ./i18n ./lock ./logger ./middleware ./notification ./queue ./session ./sms ./validate ./websocket` | 通过 |
| 竞态(bootstrap/router) | `go test -race ./bootstrap ./router` | 2 个既有测试假设问题:①`bootstrap.applyEnv` 写全局 `time.Local` 与上一用例遗留后台 goroutine 读冲突(已在 `docs/manual/testing.md` 记录);②`router.TestContextShare` 断言 `sync.Pool` 必然复用,race 模式下 pool 可丢弃条目。均非本轮改动引入,未修改生产行为 |
| 生成项目编译/测试 | `/tmp/axon-e2e2/demo`:replace + `go mod tidy && go build ./... && go test ./...` | 通过 |
| 生成项目迁移/填充/路由 | `go run . migrate && go run . seed && go run . routes:list` | 通过 |
| 生成项目 HTTP/鉴权/CSRF/优雅退出 | 端口 18091 实测(见 §4.4) | 通过 |
| 生成器安全 | `axon make` 重复/非法名 + `Generate` 非空目录 | 通过(拒绝且原文件保留) |
| 文档与索引 | `docs/README.md` 索引可达;新增快照登记 | 通过 |

## 6. 已知边界(本轮未改或为设计取舍)

1. **chunked 超大请求体**:`ContentLength == -1` 时通过 `http.MaxBytesReader` 限读;若 handler 完全不读取 body,不会主动消费后返回 413(避免为普通请求引入整包缓冲内存放大)。需要严格入口拒绝时由反代限制包体。
2. **user/ip+user 限流与认证失败**:该维度在 post-auth 槽位运行;`.Auth()` 失败的匿名请求不进入该限流器(ip 维度已前置覆盖匿名洪峰)。需要更细粒度时可在 `AuthRequired` 外叠加 ip 维度。
3. **真实消息中间件**:RabbitMQ/RocketMQ/NSQ 无真实 broker 实例,本轮通过驱动契约/单测与代码审查验证;真实 broker 语义(重投、DLX、延迟)仍需实例冒烟。
4. **Redis 延迟泵崩溃窗口**:ZREM→XADD 之间硬崩溃仍可能丢失单条延迟消息(无事务脚本);已修复重复消息被 ZSET 合并的问题。
5. **WebSocket 定向投递**:`SendToUser` 仅按 `Identity.UserID` 匹配;多租户/多 guard 同名 ID 需业务使用全局唯一 ID(已写入架构文档)。
6. **`SetCache` 覆盖**:已构造的 JWT/session/captcha/cron 持有装配期 cache;整体切换缓存后端请使用 `Options.Cache`(已写入手册)。`SetDatabase/SetRedis` 的旧实例与覆盖实例均会在关闭时释放。
7. **云厂商驱动**:mail/sms/对象存储真实凭据与网络往返未在本机执行(超时/参数边界以单元测试与 SDK 调用审查验证)。
8. **S3 ACL**:S3 驱动不支持逐对象 ACL,非空 `acl`/`WithACL` 返回明确错误;已移除文档示例中的误导配置并说明用 bucket policy。
