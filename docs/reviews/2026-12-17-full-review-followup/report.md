# 全量审查剩余问题与风险修复快照(2026-12-17 续)

> 状态:已实现|日期:2026-12-17
> 关联代码:`middleware/ratelimit.go`、`middleware/auth.go`、`bootstrap/`、`queue/redis.go`、`notification/notification.go`、`websocket/`、`app_cache.go`、`auth/`、`session/`、`captcha/`、`cron/`
> 契约:[middleware.md](../../architecture/middleware.md)、[queue.md](../../architecture/queue.md)、[notification.md](../../architecture/notification.md)、[websocket.md](../../architecture/websocket.md)
> 取代:无|被取代:无
> 前序快照:[2026-12-17-full-review/report.md](../2026-12-17-full-review/report.md)(只读,不修改历史结论)

> 快照只读:本文件记录对前序全量审查「已知边界」的续修、验收命令与仍保留的边界。

## 1. 本轮处理范围

前序快照第 6 节、框架审计第 5 节与能力覆盖第 4 节中列出的剩余问题/风险,逐项判定并在可闭环项上完成修复:

| # | 前序剩余项 | 处理结果 |
|---|---|---|
| 1 | `user`/`ip+user` 限流在 `.Auth()` 鉴权失败路径不执行 | **已修复**:抽出可复用 `middleware.RateLimiter`(同一后端/计数器,`Check` 不向下游 `Next`),`AuthRequired` 在 401 前调用失败检查;`finalizeRouter` 在 Provider 之后用最终 Redis 客户端构建 limiter,同时装入 post-auth 槽位与 `.Auth()` 失败回调。已鉴权请求只计入 user 桶,不重复计入 IP 桶;失败请求按 IP 回退桶计数,连续失败返回 429 + `Retry-After` |
| 2 | Redis 延迟消息 `ZREM`→`XADD` 存在进程崩溃窗口 | **已修复**:延迟消息改为 ZSET(唯一 token 为成员、score 为到期时间)+ HASH(token → 消息 JSON)。发布用 Lua 原子 `HSET+ZADD`;到期泵用 Lua 原子 `ZRANGEBYSCORE→XADD+HDEL+ZREM`,按批排空。相同载荷不再合并,迁移步骤不再暴露崩溃丢失窗口 |
| 3 | 通知异步重试依赖 `msg.Headers["axon:notified"]`,NSQ/RocketMQ 重投原始消息会整条重发 | **已修复**:`SendAsync` 为每条通知生成唯一 ID 写入消息体与 `Message.ID`;`Handle` 在头部记录之外,将已成功通道写入注入的 cache(`axon:notification:delivered:<id>:<channel>`,默认 24h)。头部丢失的驱动重投时仍跳过已成功通道;`Notifier.SetDedupStore(cache, ttl)` 可调 TTL/关闭;bootstrap 注入并在 `SetCache` 时传播 |
| 4 | WebSocket 入站帧被丢弃、无业务回调 | **已修复**:新增 `Connection.OnMessage(func(*Connection, []byte))`(在 `onConnect` 内注册,读泵调用;panic recover 并记录日志;nil 清除)。未注册时保持丢弃的兼容行为;读泵阻塞/长任务边界写入架构与手册 |
| 5 | 关闭后 WebSocket Redis bus 接收 goroutine 可能仍在后台拨号;`time.Local` 冗余写入触发 bootstrap 用例 `-race` 失败 | **已修复**:`redisBus.Subscribe` 使用可取消 context 并记录 receive goroutine;`Close` 取消、关闭 PubSub 并等待 goroutine 退出;`applyEnv` 仅在时区实际变化时写入 `time.Local`;`router.TestContextShare` 不再假设 `sync.Pool` 必复用,改为校验同请求共享与跨请求 scope 隔离 |
| 6 | `SetCache` 覆盖不会重绑已构造的 JWT/session/captcha/cron | **已修复**:为 `auth.JWTManager`、`GuardRegistry`、`RBACAuthorizer`、`session.Manager`、`captcha` image/behavior、`cron.Scheduler`、`notification.Notifier` 增加 cache/dedup setter;`Application.SetCache` 在 Provider 阶段传播到上述组件与通知去重;旧实例与新实例仍由 close hook 关闭 |

## 2. 本轮代码修复清单

| 领域 | 文件 | 变更 |
|---|---|---|
| 限流/鉴权 | `middleware/ratelimit.go` | 新增导出 `RateLimiter`、`NewRateLimiter`、`Middleware`、`Check`;`RateLimit` 保留旧签名并复用该实现;清理 minmax 写法 |
| 限流/鉴权 | `middleware/auth.go` | `AuthRequired` 增加可选 `onFailure ...func(*router.Context) bool`;回调返回 false 时保留已写 429/Abort,否则照常 401 |
| 引导 | `bootstrap/bootstrap.go` | ip-only 限流留在全局链;`finalizeRouter` 构造 user/ip+user limiter、注册 post-auth 并传给 auth factory;`applyEnv` 跳过相同时区写入;初始与 Provider 后为默认 notifier 注入去重 cache |
| 队列 | `queue/redis.go` | 删除 `delayedMember` JSON 包装;新增 `delayPublishScript`/`delayMoveScript` 与 `delayPayloadKey`;delayPump 批处理 Lua 迁移并记录失败日志 |
| 通知 | `notification/notification.go` | 新增 `Notifier.SetDedupStore`、`queuedNotification.ID`、`SendAsync` 生成 `uuid` 并写入消息体/ID;`Handle` 读取 cache 标记并在通道成功后写入,失败写日志不阻断 |
| WebSocket | `websocket/connection.go` | 新增 `OnMessage`/`dispatchInbound`,读泵分发入站帧,panic recover 日志 |
| WebSocket | `websocket/bus.go` | `redisBus` 增加互斥/取消/完成通道/`sync.Once`;`Subscribe` 拒绝重复订阅;`Close` 等待接收 goroutine |
| 组合根 | `app_cache.go` | `SetCache` 传播到已构造组件;自定义 authorizer/captcha 通过可选 `SetCache` 接口调用 |
| 缓存消费者 | `auth/jwt.go`、`auth/registry.go`、`auth/authorizer.go`、`session/manager.go`、`captcha/image.go`、`captcha/behavior.go`、`cron/scheduler.go` | 新增 bootstrap 期 `SetCache` 方法;cron 在新缓存不支持原子锁时保留旧锁后端并告警 |
| 路由测试 | `router/router_test.go` | 重写 `TestContextShare`,不依赖 `sync.Pool` 保留条目 |

## 3. 新增/更新测试

| 测试 | 覆盖 |
|---|---|
| `bootstrap/followup_test.go:TestBootstrapUserRateLimitCoversAuthFailures` | 无 token 首次 401、再次 429(IP 回退桶);合法 Bearer 首次 200、再次 429(user 桶),证明共享 limiter 且不重复计数 |
| `bootstrap/followup_test.go:TestBootstrapSetCachePropagatesToBuiltComponents` | Provider 中 `SetCache` 后 captcha/JWT refresh/session 写入均落到覆盖缓存 |
| `notification/notification_test.go:TestHandleDedupWithoutPersistedHeaders` | 首次 mail 失败/sms 成功;重投丢失全部头部且无 Message.ID 时仅重试 mail;sms 不重复;第三次全跳过 |
| `queue/regression_test.go:TestRedisDelayedIdenticalMessagesBothDelivered` | 增加断言:两条相同延迟消息送达后 delay ZSET 与 payload HASH 均清空 |
| `websocket/inbound_test.go:TestInboundMessageHandler` | 文本与二进制入站帧经 `OnMessage` 回调并被 `Send` 回显 |
| 既有回归测试 | 修复/保持前序 17 个回归测试文件全部通过 |

## 4. 验收命令与结果

| 验收项 | 命令 | 结果 |
|---|---|---|
| 构建 | `go build ./...` | 通过 |
| 静态检查 | `go vet ./...` | 通过 |
| 全量单测 | `go test ./...` | 通过(35 个包) |
| 全量竞态 | `go test -race ./...` | **全部 35 个包通过**(含此前失败的 `bootstrap`、`router`) |
| 变更包定向 | `go test ./middleware ./router ./queue ./notification ./websocket ./bootstrap ./auth ./session ./captcha ./cron` | 通过 |

## 5. 仍保留的边界(设计取舍/环境限制)

1. **chunked 超大请求体且 handler 完全不读取**:未知 `Content-Length` 由 `http.MaxBytesReader` 限读;handler 读取超限时 `BindAndValidate` 映射 413。若 handler 从不读取 body,不主动消费整包以避免内存放大;严格入口限制由反向代理完成。
2. **真实消息中间件/云驱动**:RabbitMQ/RocketMQ/NSQ 真实 broker 与 mail/sms/对象存储真实凭据未在本机往返验证;驱动行为由单测、契约测试与代码审查验证。
3. **NSQ lookupd 仅用于 consumer 发现**:`go-nsq` Producer 只直连 nsqd,发布仍需至少一个 `nsqd` 地址(配置契约)。
4. **`SendToUser` 仅按 `Identity.UserID`**:多租户/多 guard 同名 ID 需业务使用全局唯一 ID 或在业务侧封装定向发送(已写入 websocket 架构文档)。
5. **`httpclient.R(ctx)` 整体超时由调用方 ctx 控制**:保持调用方 ctx 身份与单次尝试 `http.Client.Timeout` 兜底;`Get/Post/Put/Delete` 已覆盖整体超时。
6. **`SetDatabase`/`SetRedis` 不重建已构造组件**:`SetCache` 已可传播;替换数据库或 Redis  Client 时,已构造的 cache(redis/database 后端)/queue/限流器/WS bus 仍持有装配期实例;文档已明确需在 Provider 中重建或通过配置/Options 注入。
7. **产品能力缺口(非缺陷)**:生成项目 `worker` 单进程消费全部 topic(无 `--only` 拆分)、`make route/resource/controller` 遵循单文件生成不改 `routes.Register`、默认 RBAC Provider 为 nil(全部拒绝)、S3 驱动不支持逐对象 ACL;均已在架构/手册中记录。
