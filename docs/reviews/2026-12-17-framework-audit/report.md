# 框架全量审查与修复报告（2026-12-17）

> 状态：已实现｜日期：2026-12-17
> 关联代码：`auth/ bootstrap/ cache/ config/ crypt/ csrf/ database/ event/ filesystem/ httpclient/ i18n/ lock/ logger/ mail/ middleware/ notification/ queue/ router/ scaffold/ sms/ support/ tracing/ websocket/`
> 契约：[framework-overview.md](../../architecture/framework-overview.md) / [core-architecture.md](../../architecture/core-architecture.md)
> 取代：无｜被取代：无

> 快照只读：本文件记录当次审查基线、逐功能清单、修复项与验证结果，不回写。

## 1. 基线

- 审查日期：2026-12-17；代码基线：`96ca337`（工作树改动前）。
- 基线验证：`go build ./... && go vet ./... && go test ./...` 全绿（239 个 Go 文件，70 个测试文件）。
- 方法：按能力拆分 7 个只读审查切片（核心/引导、日志/追踪、HTTP/中间件、数据/缓存/脚手架、鉴权/安全、异步/消息、存储/通信），逐项核对代码与 `docs/architecture/*.md`；随后做整体链路复核（装配→请求→队列/事件/通知/追踪→脚手架生成到启动），修复后补回归测试。

## 2. 审查清单（逐功能）

| # | 能力 / 包 | 审查要点 | 结论 | 处理 |
|---|---|---|---|---|
| 1 | 组合根 `app.go` + `support/` | 字段/访问器、Identity、注入 | 通过；Identity 缺 guard 导致权限缓存串 guard | 已修复：`Identity.Guard` + 权限缓存 key 含 guard |
| 2 | 配置 `config/` | 默认值/TOML/env、`${VAR}` 展开、生产日志 preset、JWT 简写 | `os.Expand` 破坏字面 `$`；Configure 无条件标记 log 显式导致生产 preset 失效；`jwt.secret` 无配置字段 | 已修复：仅 `${VAR}` 正则展开；Configure 前快照仅在实际变更时标记；`JWTConfig.Secret` 简写映射 default guard |
| 3 | 引导 `bootstrap/` | 生命周期、装配、关闭、启动校验、CLI、静态资源、健康检查 | 根静态 catch-all 与 GET 路由冲突启动 panic；空 `views/` 脚手架启动失败；shutdown hook 捕旧实例；非 serve 命令不清理；health 走全局中间件（会话/限流副作用）；`gorm_level` 未使用；非法 env 绕过安全校验；AutoMigrate 生产未拒绝；无 queue 探针；生产 memory cache 无告警 | 已修复：静态文件改为 serve 层 wrapper（不占 gin 路由树）；脚手架新增 `views/home.html`；hook 运行时解析 app getter；命令 `defer shutdownBooted`；健康路由 `.Raw()`；`gorm_level` 注入连接默认；env 白名单；`database.SetEnv` + AutoMigrate 生产拒绝；queue `Prober`；生产本地 cache 告警；`RunCloseHooks` 消费式幂等 |
| 4 | 日志 `logger/` | Init/Sync/Rotate/Mask/gorm/gin | gorm `Scan` 绕过 ParamsFilter；Mask 不匹配带引号列名；错误文本未脱敏；RotateWriter 不关闭文件句柄 | 已修复：设 `RecorderParamsFilter`；Mask 支持表限定/引号；错误与 Info/Warn/Error 文本 Mask；RotateWriter 关闭 lumberjack + `Sync` |
| 5 | 追踪 `tracing/` + `middleware/tracing.go` | Init/Shutdown 并发、gorm/http/queue 埋点、disabled 路径 | Init/Shutdown 并发可覆盖新 provider；queue 消费 panic span 记为成功；gorm 错误文本未脱敏 | 已修复：全局 provider/propagator 更新纳入锁且 shutdown 后校验归属；queue handler panic 记录并重抛；gorm span 错误 Mask |
| 6 | 路由 `router/` | Context 池、Build、链顺序、Resource/Fallback/NoRoute、URL、验证、视图、CSRF 渲染 | Build 并发竞态；NoRoute 不跑全局中间件；预路由 413 绕过中间件；catch-all 与自动 OPTIONS 冲突；`SetMaxBodyBytes` 无 rewriter 时失效；`BindAndValidate` 无 validator 静默跳过 / chunked 超限返 422；URL `:param` 支持 `/` 可改变路由段；CSRF token Regenerate 后渲染陈旧 | 已修复：Build 加锁；NoRoute 固定全局链；body-limit 进链 + 预路由超限交链处理；OPTIONS 生成规避 catch-all 冲突；默认 validator；`MaxBytesError`→413；`:param` 拒绝 `/`；`csrfToken` 检测 `_csrf_sid` 不匹配时轮换 |
| 7 | 中间件 `middleware/` | AccessLog/Recovery/RequestID/CORS/Lang/Session/CSRF/MethodOverride/RateLimit/BodyLimit/Auth | Accept-Language 含坏项整头丢弃；Recovery 缺 trace_id；Bearer 子协议格式不支持浏览器 token；user 维度限流在 auth 失败路径不触发 | 已修复：逐项解析并跳过坏项；Recovery 用 `WithContext`；bearer 支持 `Bearer, <jwt>` / 单 JWT 协议 / 原始 `Bearer <jwt>`；限流失败路径见 §5 遗留项 |
| 8 | 数据 `database/` | DSN、Manager、事务传播、Model/Repository、迁移 | `ForceDelete` 非数字字符串当 raw SQL（可整表删除/注入）；Postgres 空值 DSN 破坏解析；雪花节点固定 1 多实例碰撞；生产 AutoMigrate 未拒绝 | 已修复：`Where("id = ?", id)`；`pgQuote` 空/空白加引号；`SetNodeID` + `app.snowflake_node`（0..1023）；AutoMigrate 生产拒绝 |
| 9 | 缓存 `cache/` | memory/redis/ristretto/database、原子锁、TTL | Ristretto key 索引无界增长（TTL/淘汰不清理） | 已修复：索引记录过期时间并周期/命中缺失清理 |
| 10 | 鉴权 `auth/` | 算法白名单、issuer/audience、refresh 轮换/撤销、RBAC/Policy | 多 guard 权限缓存串用；Refresh 与 RevokeAll 竞争可留下有效 refresh；`InvalidateUser` 忽略错误 | 已修复：guard 入 Identity 与缓存 key；按用户锁（AtomicLockStore/本地回退）；`InvalidateUser` 返回 error 并前缀删除全部 guard |
| 11 | 加解密 `crypt/` | AES-GCM/HMAC/Hash、版本轮换、Encrypted | 第二次轮换后旧 `v2:` 密文不可解；VerifyHash 恶意参数 panic；Encrypted.Scan(nil) 失败 | 已修复：解密在 GCM 认证保护下尝试已知密钥回退；参数边界校验；Scan(nil) 返回空值 |
| 12 | 会话/CSRF `session/` `csrf/` `middleware/csrf.go` | cookie/并发合并/TTL/Regenerate/CSRF 绑定 | 渲染时 CSRF 绑定旋转缺失（见 #6） | 已修复；`csrf.SessionIDKey` 共享常量 |
| 13 | 锁/定时 `lock/` `cron/` | owner 校验、心跳、panic 释放、cron 锁 | `Lock.Do` 丢失所有权后仍返回 nil | 已修复：Release 返回 false → `ErrLost`（fn 错误优先） |
| 14 | 验证码 `captcha/` | image/behavior、一次性消费、容差解析 | 未发现缺陷 | 无需改动 |
| 15 | 队列 `queue/` | 接口/重试/DLQ/延迟/各驱动 | Redis 缺字段断言 panic、非法 payload 静默丢弃且不 DLQ、补发失败仍 XACK、未回收 pending、建组 `$` 丢历史消息、延迟泵重复/丢失；RabbitMQ 延迟队列未绑定/默认 exchange 绑定报错/重发失败仍 ack；NSQ DLQ 失败仍 FIN、Attempts 偏移、Headers 丢失；RocketMQ DLQ 失败仍 ack、ID 被覆盖；database 毒行卡死消费者、lease 无 owner 校验；memory 共享指针/重试扩散；panic 堆栈未落日志 | 已修复（全部上述项）；新增 `Prober` 供 `/readyz`；回归测试覆盖 Redis 先发后消、Redis/database 毒消息 DLQ + 消费者继续 |
| 16 | 事件 `event/` | Dispatcher/WorkerPool/queue bridge | WorkerPool 单 worker 重入 Submit 死锁；异步错误走 stdlib log | 已修复：有界等待 + done 通道避免死锁；默认错误走 zap；饱和丢弃走 onError |
| 17 | 通知 `notification/` | 多通道失败隔离、异步 | 异步重试整条重发已成功通道 | 已修复：`axon:notified` 头记录成功通道，驱动持久化头时只重发失败通道 |
| 18 | HTTP 客户端 `httpclient/` | 超时/重试/请求体回放/脱敏/request-id | `timeout` 仅单次尝试，未覆盖重试 | 已修复：便捷方法按整体 deadline 覆盖重试；`R(ctx)` 保持 ctx 身份 |
| 19 | WebSocket `websocket/` | hub/room/user/bus/升级鉴权 | 浏览器子协议鉴权不可用（`Bearer <token>` 非合法 token、未回显协议）；bus 错误静默；onConnect panic 泄漏连接 | 已修复：支持 `["Bearer", jwt]` / 单 JWT 协议并回显；bus 错误日志；onConnect panic 关闭连接 |
| 20 | 文件存储 `filesystem/` | local 越界、多盘、云驱动 URL/签名/Copy/List/ACL | Kodo 签名 URL 无 scheme 且不转义；OSS/OBS scheme 处理错误；COS Copy 双重转义；OSS/COS/OBS List 不分页；`Disk("")` 报错；local List 先截断后排序；云盘 ACL 默认值丢失；S3 ACL 静默忽略 | 已修复（全部上述项；S3 显式返回不支持 ACL 错误） |
| 21 | 短信 `sms/` | 驱动注册/归一/生产拒绝/云驱动 | Params 与 ParamsMap 同传时各驱动选择不一致 | 已修复：统一拒绝同时传两者 |
| 22 | 邮件 `mail/` | smtp/云驱动、附件/内联、生产拒绝 | SendCloud Inline 当普通附件；Tencent Inline 静默降级 | 已修复：SendCloud 用 `embeddedImage` + `embeddedCid`；Tencent 显式报错 |
| 23 | 脚手架 `scaffold/` | 模板生成、make、迁移 | 空 views 启动失败；`make model` `time.Time` 不 import；并发 migration 版本冲突 | 已修复：starter view 模板；字段 import 推导与非法包拒绝；迁移版本独占锁文件 |
| 24 | 视图/Vite/i18n/validate/testutil/factory/seed/scaffold 其他 | 模板克隆、manifest、翻译、校验、测试辅助 | i18n 单 `map[string]string` 参数被丢弃；其余未发现缺陷 | 已修复：模板数据支持 `map[string]string` |

## 3. 整体链路审查

- **bootstrap 装配与关闭**：config → logger/tracing → router → assemble（crypt→db→redis→cache→jwt/authorizer→filesystem→httpclient→queue→event→i18n→validate→captcha→sms→mail→session/csrf→view→cron→ws→notification）→ providers → finalize → validate → commands。中途失败 defer 执行 close hooks；hooks 幂等消费；hook 解析 app getter；非 serve 命令 `defer shutdownBooted`；serve 信号路径与 ListenAndServe 错误路径 cleanupOnce 单次执行。
- **请求链路**：serve 层静态文件 wrapper → Router.Handler（body 上限 / MethodOverride 预路由）→ gin → mountContext → AccessLog → Recovery → RequestID → Tracing → CORS → BodyLimit → Lang → Session → CSRF → 用户/路由中间件 → auth → perm → postAuth(限流) → handler；未匹配请求走 NoRoute 同一全局链；健康检查为 Raw 路由绕过全局链。
- **跨能力链路**：tracing 包装 queue（供 event/notification 复用）→ queue 驱动重试/DLQ → event queue bridge / notification async；日志/追踪/queue header 透传（NSQ 用框架信封保留 Headers）；tracing OnGorm/OnHTTPClient 在 provider 后挂载；app close hook 逆序关闭 ws→notification queue→event→queue→httpclient→view/cron→...→db。
- **脚手架端到端冒烟**：`axon new example.com/demo` → 写入本地 replace → `go mod tidy` → `go build ./...` → `go run . routes:list` → `go run . serve`；实测 `/healthz` 200、`/readyz` 200、`/robots.txt` 200（text/plain）、`/` 返回统一成功信封、未匹配路径 404 且写访问日志；进程收到 SIGTERM 后 cron 停止并正常退出。

## 4. 验证（修复后）

- `go build ./...`：通过
- `go vet ./...`：通过
- `go test ./...`：全部通过（含新增回归测试）
- 新增/更新回归测试覆盖：
  - `database`: ForceDelete 非数字 ID 不整表删除、`SetNodeID` 节点位、Postgres 空凭据 DSN；
  - `config`: 字面 `$` 保留；
  - `crypt`: 二次密钥轮换回解、恶意 hash 参数、NULL 扫描；
  - `auth`: 多 guard 权限缓存隔离、`jwt.secret` 简写；
  - `router`: NoRoute 全局中间件、Raw 路由绕过、Regenerate 后渲染 CSRF 轮换；
  - `logger`: 引号/表限定列名脱敏；
  - `httpclient`: 重试整体超时；
  - `websocket`: 浏览器子协议鉴权；
  - `queue`: Redis 先发后消、Redis/database 毒消息进 DLQ 且消费者继续；
  - `i18n`: `map[string]string` 模板数据；
  - `bootstrap`: 静态文件 handler；
  - `filesystem`: `Disk("")`、local List 限流排序、OSS 带 scheme endpoint、Kodo 签名 URL HTTPS + 转义；
  - `scaffold`: `time.Time` 字段 import、不支持包拒绝。

## 5. 遗留项 / 已知限制

1. **user / ip+user 限流在认证失败路径**：bootstrap 将 user 维度限流放在 postAuth 槽位；`.Auth()` 路由无 token/坏 token 时 `AuthRequired` 先 401 abort，限流器不执行。修复需要认证与限流链耦合（或前置 IP 闩锁策略），本次未改，避免引入双重计数语义变化。
2. **NSQ lookupd 仅支持 consumer 发现**：go-nsq `Producer` 只支持直连 nsqd，因此 `queue.nsq.lookupd` 配置用于 consumer；生产仍要求至少一个 `nsqd` 用于发布。
3. **RabbitMQ / RocketMQ / NSQ 真连往返**：本机无实例，仅通过 mock 内存队列路径与单测验证；真实 broker 语义（RocketMQ 重投属性、RabbitMQ DLX 路由）待有实例环境冒烟。
4. **Redis 延迟泵崩溃窗口**：延迟消息先 `ZREM` 原子抢占再 `XADD`，失败会回写 ZSET；进程在两步之间硬崩溃仍可能丢失单条延迟消息（无事务脚本）。业务可用 outbox/持久化表弥补。
5. **通知异步重试去重**：依赖队列驱动持久化 `msg.Headers`；NSQ/RocketMQ 重投原始 broker 消息时不携带更新后的头，失败通道重试可能整条重发。
6. **`httpclient.R(ctx)` 逃逸口**：保持调用方 ctx 身份（测试与语义契约），整体超时由调用方 ctx 控制；底层 `http.Client.Timeout` 按单次尝试兜底。便捷方法 `Get/Post/Put/Delete` 已覆盖整体超时。
