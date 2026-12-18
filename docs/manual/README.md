# Axon 使用手册

> 状态:已确认|日期:2026-12-17
> 关联代码:`app.go`、`bootstrap/`、各能力包
> 契约:[framework-overview.md](../architecture/framework-overview.md)、`docs/architecture/*.md`
> 取代:无|被取代:无

本目录包含**全局入门**与**按能力/功能**拆分的使用说明(索引 1 篇 + 全局入门 3 篇 + 能力文档 29 篇,共 33 篇,与实际文件数一致)。第一次使用请先读下面「全局入门」;每篇能力文档包含配置键、接入方式、使用步骤、示例代码、生成项目对应文件和注意事项。设计契约、边界与决策仍以 `docs/architecture/` 为准;开发任务与整改进度见 [../project/tasks.md](../project/tasks.md)。

## 全局入门(先读这些)

| 文档 | 回答什么问题 |
|---|---|
| [getting-started.md](getting-started.md) | 如何安装/构建 CLI、创建第一个项目、启动并验证、常见排错 |
| [project-structure.md](project-structure.md) | 生成项目的目录结构、启动与请求链路、ServiceProvider 与扩展位置 |
| [configuration.md](configuration.md) | 配置如何加载/覆盖、全部配置段与默认值、环境变量、生产校验、多实例清单 |

仓库根目录 [README.md](../../README.md) 是统一总入口(项目介绍、安装、5 分钟快速开始、目录与配置速览、文档地图)。

## 文档索引

| 能力 | 使用文档 | 架构契约 |
|---|---|---|
| 组合根、启动、配置 | [bootstrap-config.md](bootstrap-config.md) | [core-architecture.md](../architecture/core-architecture.md) |
| HTTP/路由/响应/中间件 | [http.md](http.md) | [core-architecture.md](../architecture/core-architecture.md)、[middleware.md](../architecture/middleware.md) |
| 鉴权与权限(JWT/RBAC/Policy) | [auth.md](auth.md) | [auth.md](../architecture/auth.md) |
| 通用工具(util) | [utils.md](utils.md) | [utils.md](../architecture/utils.md) |
| 接口文档(OpenAPI 3 + Scalar UI) | [api-docs.md](api-docs.md) | [api-docs.md](../architecture/api-docs.md) |
| 会话(session) | [session.md](session.md) | [session.md](../architecture/session.md) |
| CSRF | [csrf.md](csrf.md) | [session.md](../architecture/session.md) |
| Cookie(业务 cookie) | [cookie.md](cookie.md) | [cookie.md](../architecture/cookie.md) |
| 缓存、Redis、分布式锁 | [cache-redis-lock.md](cache-redis-lock.md) | [cache.md](../architecture/cache.md)、[lock.md](../architecture/lock.md) |
| 消息队列(queue/job) | [queue.md](queue.md) | [queue.md](../architecture/queue.md) |
| 事件(event/listener) | [event.md](event.md) | [event.md](../architecture/event.md) |
| 异步 worker | [worker.md](worker.md) | [scaffold.md](../architecture/scaffold.md) |
| 通知(多通道) | [notification.md](notification.md) | [notification.md](../architecture/notification.md) |
| 邮件(mail) | [mail.md](mail.md) | [mail.md](../architecture/mail.md) |
| 短信(sms) | [sms.md](sms.md) | [sms.md](../architecture/sms.md) |
| 数据库/模型/Repository/迁移 | [database.md](database.md) | [database.md](../architecture/database.md) |
| 工厂与数据填充 | [factory-seed.md](factory-seed.md) | [factory.md](../architecture/factory.md) |
| 文件存储(storage) | [storage.md](storage.md) | [storage.md](../architecture/storage.md) |
| HTTP 客户端(httpclient) | [httpclient.md](httpclient.md) | [httpclient.md](../architecture/httpclient.md) |
| 验证码(captcha) | [captcha.md](captcha.md) | [captcha.md](../architecture/captcha.md) |
| WebSocket | [websocket.md](websocket.md) | [websocket.md](../architecture/websocket.md) |
| 定时任务(cron) | [cron.md](cron.md) | [cron.md](../architecture/cron.md) |
| 加解密(crypt) | [crypt.md](crypt.md) | [crypt.md](../architecture/crypt.md) |
| 表单验证(validate) | [validate.md](validate.md) | [validate.md](../architecture/validate.md) |
| 本地化(i18n) | [i18n.md](i18n.md) | [i18n.md](../architecture/i18n.md) |
| 视图与 Vite(view/vite) | [view-vite.md](view-vite.md) | [view.md](../architecture/view.md)、[vite.md](../architecture/vite.md) |
| 日志与追踪(logger/tracing) | [logger-tracing.md](logger-tracing.md) | [logger.md](../architecture/logger.md)、[tracing.md](../architecture/tracing.md) |
| 测试(testutil) | [testing.md](testing.md) | [testing.md](../architecture/testing.md) |
| CLI、console、make 与模板 | [cli-scaffold.md](cli-scaffold.md) | [core-architecture.md](../architecture/core-architecture.md)、[scaffold.md](../architecture/scaffold.md) |

## 共同基础

### 两个入口

- **进程级**:`*axon.Application`(组合根),通过 `app.DB()`、`app.Cache()`、`app.JWT()`、`app.Notifier()`、`app.Queue()`、`app.EventDispatcher()`、`app.Cron()`、`app.Cipher()`、`app.Mailer()`、`app.SMS()`、`app.Filesystem()`、`app.HTTPClient()`、`app.Captcha()`、`app.WebSocket()`、`app.Config()`、`app.Logger()`、`app.I18n()`、`app.Validator()`、`app.Cookie()`、`app.Session()` 访问能力单例。
- **请求级**:`*router.Context`(`c`)内嵌 `*gin.Context`,提供 `c.Success/Fail/FailWithData/Paginate/SuccessCursor/CursorPaginate`、`c.Identity()`、`c.Can(action, resource)`、`c.Session()`、`c.Cookies()`、`c.T/Lang/SetLang()`、`c.BindAndValidate()`、`c.Render()`、`c.RequestID()`、`c.URL()` 等。

### 生成项目如何运行

```bash
cd demo   # 进入 axon new example.com/demo 生成的项目目录
go mod tidy
go run . migrate            # 执行 starter post 表迁移
go run . seed               # 运行 starter PostSeeder(写入 2 条 post)
go run . serve              # HTTP + 静态资源 + cron
go run . routes:list
go run . docs:generate --out docs/openapi.json # 生成 OpenAPI 3.0 文档
go run . token:issue u1 --roles admin # 本地演示 JWT(production 需 --force)
go run . hello World
go run . worker             # 异步消费者:事件桥/通知/注册 job
```

### 配置总则

- 完整全局配置说明见 [configuration.md](configuration.md)(加载优先级、环境变量映射、全部配置段、production 安全校验、多实例清单)。
- 配置环境值推荐用短名占位符:`.env`(已 gitignore)提供变量,`config.toml` 用 `${VAR:-default}` / `${VAR}` 引用(如 `${APP_KEY}`、`${JWT_SECRET}`、`${DB_HOST:-127.0.0.1}`);推荐短名见生成项目 `.env.example`;`AXON_*` 自动映射仍兼容。
- 逐键总契约见 [framework-overview.md](../architecture/framework-overview.md) §6;各能力文档给出常用键。
- 业务配置段(`config/*.go` 类型化定义)与 `config.toml [section]` / `<section>.toml` / 环境变量合并加载;需要在线修改的开关/阈值/TTL 覆盖在同一个段上用 `Section.Set/SetTemp/Watch`,详见 [configuration.md](configuration.md)。

### 生成项目示例文件对照

- Web/视图/i18n/session/cookie/CSRF:`views/home.html`、`views/prefs.html`、`internal/handlers/home.go`、`internal/handlers/ping.go`、`internal/requests/echo.go`、`app/routes/{routes,web,api,ws}.go`
- 鉴权:`GET /api/me`(`internal/handlers/auth.go`, `.Auth()`)、`app/console/token.go`(`token:issue` 演示 JWT,production 需 `--force`)、`internal/policies` + `axon make policy`
- 数据库:`internal/models/post.go`、`internal/repositories/post.go`、`database/migrations/00001_create_posts.sql`、`database/factories/post.go`、`database/seeders/post.go`;`app/providers/app.go` 的 `AppServiceProvider` 调用 `factories.Bind(app)`/`seeders.Bind(app)`/`policies.Bind(app)`
- 注册表与 starter:`internal/{events,listeners,jobs,notifications,policies,tasks}`、`internal/events/user_registered.go`、`internal/listeners/user_registered.go`、`internal/jobs/demo.go`、`internal/notifications/welcome.go`
- 能力示例包:`examples/{auth,cache,crypto,notification,queue_event,cron,storage_http,captcha_ws,validation,database,mail_sms,i18n,utils}.go`(随 `go build ./...` 编译,不注册路由);业务配置段示例:`config/{config,payment}.go`(init 自动注册,main 传入 `ConfigSections`)
- CLI:`app/console/{hello,token,worker}.go`;业务 Provider 接线:`app/providers.go`
