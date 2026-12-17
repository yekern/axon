# 按功能切片审查与整体链路审查快照(2026-12-17)

> 状态:已确认|日期:2026-12-17
> 范围:全部 37 个包、`docs/manual` 33 篇、`docs/architecture`、生成项目模板/示例/测试
> 关联文档:[docs/README.md](../../README.md)、[framework-overview.md](../../architecture/framework-overview.md)、[core-architecture.md](../../architecture/core-architecture.md)、[config-system.md](../../architecture/config-system.md)

## 1. 审查方式

按功能拆成 6 个切片并行审查,每个切片同时核对「实现 / 文档描述 / 生成项目示例 / 测试」,再统一复核与修复:

| 切片 | 覆盖 |
|---|---|
| HTTP/Core | `http`、`middleware`、`session`、`csrf`、`cookie`、`view`、`i18n`、`validate`、`testutil` 及对应手册/架构 |
| Context/Keys | `router/context*.go`、`support/keys.go`、bootstrap/testutil/中间件 KV 注入与使用、Context 文档约定 |
| Auth/Config | `auth`、`crypt`、`config`(含 Section 合并)、`util` 及配置/认证/加密文档与模板 |
| Scaffold/Docs | `bootstrap`(CLI/serve/migrate/seed)、`cmd`、`apidoc`、`scaffold` 模板/示例/测试、根文档与手册 |
| Data/Storage | `database`、`factory`、`seed`、`cache`、`redis`、`lock`、`filesystem`、`httpclient`、`logger`、`tracing` |
| Async/Infra | `queue`、`event`、`notification`、`mail`、`sms`、`cron`、`websocket`、`captcha`、`vite` |

## 2. Context 增量方法与 KV key 合并审视

- `support.ContextKey` 改为 `string` 类型别名:调用点可直接使用 `support.IdentityKey` 等常量,不再需要 `string(...)` 转换。
- 所有框架 KV key 统一以保留前缀 `axon:` 命名并集中到 `support/keys.go`:
  `IdentityKey`、`SessionKey`、`CookieKey`、`NoCSRFKey`、`AuthorizerKey`、`ViewKey`、`ConfigKey`、`DBKey`、`CacheKey`、`RedisKey`、`LoggerKey`、`ContextInstanceKey`。
- 删除从未写入/读取的死常量 `ScopesKey`、`I18nKey`、`ValidateKey`;`Context.T/BindAndValidate` 明确走 `Router.i18n`/`Router.validator`,`scopes` 走 `Context` 内部字段。
- `bootstrap`、`router/context_view.go`、`router/router.go`、`testutil` 全部改用常量,不再散落 `"view"`/`"config"`/`"db"` 等裸字符串。
- Context 方法命名/边界一致性:`Context.URL()` 对 nil router/Context 安全;`T`/`FailWithData` 对 nil router 安全;`Require` 对多权限逐个写入作用域缓存并复用;`AuthRequired` 在 `onFailure` 返回 false 时强制 `Abort()`;`.Auth()` 路由自动豁免 CSRF,使缺失/非法 token 能到达 401 与 user/ip 限流槽位,而不是被 CSRF 提前 403。
- `docs/architecture/core-architecture.md` §4、`auth.md`、`view.md`、`docs/manual/testing.md`、`docs/project/tasks.md` 已同步为实际结构与 key 常量。

## 3. 确认并修复的主要缺陷

### 3.1 配置与加密

- `config.Load` 的 `${VAR}` 展开改为**仅对 TOML 文件值**在合并环境变量之前执行:修复 `AXON_*` 字面值含 `${...}` 被二次展开、以及 `time.Duration` 字段占位符无法解码的问题。
- `jwt.guards.default.*` 注册环境变量绑定,`AXON_JWT_GUARDS_DEFAULT_ALGO`/`TTL` 等在未写表时生效。
- `Section[T]` 增加深拷贝(tag struct/切片/map/pointer,纯值类型零拷贝)、`time.Time` 反序列化、`Set/SetTemp/Watch` 类型校验;修复过期临时值被迟到 timer 重复通知。
- `crypt` 补充错误密钥/密文篡改测试;文档修正 `Scan(nil)` 语义。

### 3.2 HTTP / 会话 / 中间件

- Session 失效保存(`isInvalid`)不再写删除 cookie,避免并发轮换后的新 cookie 被旧请求清除;`Regenerate` 失效分支同样不再删除 cookie。
- 已补齐 `i18n` 复数对 int8/16/32/64、uint/float64 等类型的支持;生成项目语言包补齐 `validation.max`/`validation.email`。
- 明确并文档化「已知 Content-Length 超限在全局中间件前直接 413(防放大),Raw 路由仍包 `MaxBytesReader`」的取舍。
- 修复 `validate.md` 中不存在的 map 校验 API 与 400/422 描述。

### 3.3 数据库 / 存储 / 缓存 / 锁 / 日志

- `Migrator.Fresh` 在 drop 之前预检 migration provider/Status:空迁移目录或重复版本不再清空数据库。
- Repository `List`/`ListCursor` 的过滤与排序统一引用/转义标识符,关键字列名安全。
- Snowflake 时钟回拨时仅递增序列位,不破坏节点/时间高位;序列耗尽返回错误。
- MySQL DSN 改用 `mysql.Config.FormatDSN` 处理 IPv6 host、database 转义、参数解码;`cache/database SetNX` MySQL `clientFoundRows` 场景校验实际存储 payload;Ristretto Set 校验落盘并清理 key 索引;本地文件 `List` 解析符号链接根并过滤越界条目;OBS 使用统一超时 transport;Kodo BucketManager/FormUploader 使用受控 HTTP client;presign TTL 拒绝 `<1s`。
- `logger.Mask` 识别 `client_secret`/`auth_token`/`user_password` 等 snake_case 凭据键与常见 token 头;补充测试。
- `lock` 每次 `Acquire` 生成新 owner token,并串行化同一实例本地获取(持有期间再次 Acquire 返回 false),降低共享实例重入/过期接管风险。
- 文档修正 cache `Get` 内存后端引用语义、存储云盘测试覆盖声明、S3 ACL 说明等。

### 3.4 队列 / 事件 / 通知 / 定时 / 实时

- `retry_max <= 0` 语义明确为首次失败即死信,不再无限重试;Memory 队列重试循环响应 ctx 取消并退避。
- Redis 消费者名加入实例 UUID,在途 entry 心跳续期 + 本进程在途跳过,避免 XAUTOCLAIM/并发消费抢占长任务;RabbitMQ 使用 Qos + worker pool 支持并发,延迟消息改为按 TTL 分桶的队列级 `x-message-ttl` 队列避免队头阻塞;NSQ 设置 `MaxInFlight`;RocketMQ 支持凭据/并发 goroutine 配置,超过 2h 延迟返回错误。
- `event.EmitQueue`/`EmitAsync` nil 事件保护;队列消息 ID 改为每次发送唯一 UUID;`Notifier.Handle(nil)` 保护;bootstrap 不再覆盖 Provider 显式设置的 dedup cache(nil 关闭也保留);mail 校验 `ContentType` CR/LF;cron 强制本地重叠保护与 Stop/Start 代际保护;WebSocket Close 后拒绝新注册。

### 3.5 API 文档 / 脚手架 / 文档

- OpenAPI `$ref` 字段的 `doc`/`example` 改为 `allOf` 包裹(避免 Reference Object 忽略兄弟字段);object `validate:"len"` 映射 `minProperties`/`maxProperties`;`scalar_js_url` 拒绝 `//` 协议相对地址与反斜杠;`PingQuery` 移除未被 handler 执行的 `validate:"max=50"`。
- 生成项目 README 统一使用单数 `post` 表名;`.env` 以 `0600` 写入;配置模板/手册同步 typed config sections 与 `ConfigSections`。
- 修正配置最小示例、API docs 校验范围、队列/事件/通知/缓存/存储/视图等文档与实现偏差;全量文档链接与状态头通过检查。

## 4. 验证结果

| 检查 | 结果 |
|---|---|
| `go build ./...` | 通过 |
| `go vet ./...` | 通过 |
| `go test ./...` | 37 个包全部通过 |
| `go test -race ./...` | 37 个包全部通过 |
| 生成项目端到端 smoke | `axon new` + 本地 replace + `go mod tidy`;`go test ./...`、`make handler/model/request` 后 `go build ./...`、`migrate`、`seed` 全部通过 |
| 生成项目配置合并 smoke | `config.toml [payment]` + `payment.toml` + `${PAY_SMOKE_KEY}` 合并为强类型值;`SetTemp` 覆盖与 `Reset` 回退正确 |
| API docs CLI smoke | 生成项目 `go run . docs:generate > openapi.json` 退出码 0,stdout 可被 JSON 解析,日志写 stderr,输出 OpenAPI 3.0.3 |
| 文档链接检查 | `ALL_LINKS_OK`(排除 reviews 快照) |

## 5. 已知边界(未做线上集成验证)

- Redis/NSQ/RabbitMQ/RocketMQ 云驱动、OBS/Kodo/OSS/COS 真实网络路径只做单元/选项/构造级验证;生产前需按实际 broker/厂商做集成测试。
- RabbitMQ 延迟桶按不同毫秒 TTL 创建独立 durable 队列(`topic.delay.<ms>`),业务应限制延迟取值种类。
- 静态框架 `Config` 仍不做整树 Viper Watch 热替换;业务配置段运行时更新统一走 `Section.Set/SetTemp/Watch`。
