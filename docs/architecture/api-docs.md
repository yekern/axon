# API 文档(OpenAPI 3 + Scalar UI)

> 状态:已确认|日期:2026-12-17
> 关联代码:`router/route.go`、`router/router.go`、`apidoc/{apidoc.go,scalar.go}`、`apidoc/internal/{schema,openapi}`、`bootstrap/internal/{routerwire,cli}`、`config/types/apidocs.go`、`scaffold/templates/{app/routes/api.go,internal/requests/ping.go,config.toml}.tmpl`
> 契约:[core-architecture.md](core-architecture.md) §5.1 / §6、[framework-overview.md](framework-overview.md)
> 取代:无|被取代:无

## 1. 需求

为 Axon 的 handler 生成统一、可用的接口文档:

- canonical 输出为标准 **OpenAPI 3.0.3 JSON**;不使用注释注解与路由定义两份源。
- 从现有 chainable `router.Route` 元数据推导 operation、tag、安全要求、权限扩展和 CSRF 标记。
- 从 DTO struct 反射生成 JSON Schema,复用现有 `json/form/query` 与 `validate` tag。
- CLI 可导出文档文件(`go run . docs:generate --out docs/openapi.json`);运行时可选挂载 `/openapi.json` 与 Scalar UI `/docs`。
- 不改变现有 `func(*router.Context)` handler 签名;未声明文档的路由仍可生成基础 operation,支持渐进补齐。

## 2. 设计

### 2.1 分层与数据流

```
router.Route fluent metadata (.Summary/.Tags/.Query/.Request/.Response/.Auth/.Perm/.Hidden)
        │
        ▼  Router.Routes() -> []RouteInfo{Docs, Raw, Upgrade, Auth, Guard, Permissions, NoCSRF}
apidoc.Generate(routes, Options) -> OpenAPI Document (typed structs)
        ├── apidoc.MarshalJSON(doc) -> bootstrap `docs:generate` CLI / GET /openapi.json
        └── apidoc.ScalarHTML(specPath, scalarJSURL, title) -> GET /docs
```

- `router` 只定义与 OpenAPI 无关的文档数据: `RouteDocs`、`RouteResponseDoc` 与 fluent 方法,不依赖 `apidoc`。
- `apidoc` 只依赖 `router`、内部 `apidoc/internal/{schema,openapi}` 与 Go 标准库,不引入第三方 OpenAPI 库;OpenAPI JSON 结构由 `apidoc/internal/openapi` 强类型结构体序列化,字段顺序/键稳定。T110 后 `apidoc` 顶层仅保留 `Options/Document/...` 类型别名、`Generate/MarshalJSON` facade 与 `ScalarHTML`;`internal/schema` 负责反射 DTO schema,`internal/openapi` 负责 operation/parameter/response/JSON 生成,互不反向 import public `apidoc`。
- `bootstrap`/`bootstrap/internal/routerwire` 负责 CLI 与运行时装配: `docs:generate` 通过 `boot()` 加载真实业务路由;`routerwire.RegisterAPIDocs` 在 `routerwire.FinalizeRouter` 注册 raw 路由,惰性 `sync.Once` 生成并缓存 spec。

### 2.2 Route 文档元数据

`RouteDocs` 字段与 fluent 方法:

| 方法 | 作用 |
|---|---|
| `.Summary(s)`, `.Description(s)` | operation summary/description |
| `.Tags(tags...)` | OpenAPI tag(可多次追加);未设置默认 `default` |
| `.Deprecated()` / `.Hidden()` | 标废弃 / 从文档排除(HTML、特殊路由) |
| `.Query(model)` | 零值 struct,字段用 `query`/`form`/`json` tag 与 `validate` tag 生成 query 参数 |
| `.Request(model)` | 零值 struct,生成 `application/json` requestBody schema |
| `.Response(status, description, body)` | 可多次调用生成多个状态码响应;`body` 为响应 `data` DTO;`nil` 表示仅信封/错误 |
| `.Doc(RouteDocs)` | 批量设置元数据(拷贝 slice) |

`RouteInfo` 额外暴露 `Raw`、`Upgrade`、`Docs`,保证 generator 可过滤健康探针、raw 路由与 WebSocket upgrade 路由;业务 Web 路由可在模板中显式 `.Hidden()`。

### 2.3 Schema 推导(`apidoc/internal/schema/schema.go`)

- 命名 struct 放入 `components.schemas` 并以 `$ref` 引用;类型重名时追加包名/序号消歧;递归/自引用通过已注册组件名安全终止。
- 支持基本类型、指针(`nullable:true`,对 `$ref` 使用 `allOf` + `nullable`)、slice/array、`[]byte`(base64 string)、map(string key -> object additionalProperties)、匿名 struct、`time.Time`(string date-time)、实现 `encoding.TextMarshaler` 的自定义类型(string)。
- struct 字段:读取 `json` tag(支持 `-`、omitempty);匿名嵌入 struct 展开;`doc` tag 写入 description;`example` tag 写入 example。
- `validate` tag 映射: `required`(schema `required` 数组)、`min/max/len`(按类型映射 minLength/maxLength、minimum/maximum、minItems/maxItems、minProperties/maxProperties)、`gte/lte/gt/lt`、`oneof`(enum)、`email`/`url`/`uuid`,以及 `alpha`/`alphanum`/`numeric` 常用 pattern;未知规则忽略不报错。
- Query 参数:反射 `.Query(model)` struct,`query` tag 优先于 `form`/`json`;`in: "query"`、`required` 由 `validate:"required"` 推导,路径参数从 Gin 路径 `:id` / `*rest` 自动转换为 `{id}` / `{rest}` 并标记 required。

### 2.4 操作与响应信封

- `operationId`:优先 `Route.Name()`;未命名时 `method_sanitizedPath`;重复时追加 `_2`, `_3`。
- 安全方案:`.Auth()` 生成 `security: [{bearerAuth: []}]`;`.AuthOptional()` 同时允许匿名 (`{}`);非默认 `.Guard(name)` 使用 `bearerAuth_<sanitized guard>` scheme(HTTP bearer, bearerFormat JWT)。`.Perm(...)` 写入 `x-required-permissions`;非安全方法且未 `.NoCSRF()` 写入 `x-csrf-required:true`;命名 guard 写入 `x-jwt-guard`。
- 响应统一包裹为标准 `http.Response` 信封(`code/message/data/request_id`,以及 `pagination`/`cursor` 引用);显式 `.Response` 的 `body` 作为 `data` schema;`auth` 路由自动补 401,带 `Perm` 自动补 403;400/422/429 等由 handler 文档按需声明。
- 标准 `components.schemas`: `ErrorResponse`、`Pagination`、`CursorPagination`。
- `.Raw()`、`.Upgrade`、`.Docs.Hidden` 路由跳过;文档自身 `/openapi.json`、`/docs` 以 `.Raw()` 注册,不会出现在 spec。
- T110 结构拆分:`internal/openapi` 的 `operation` 已拆为参数/query 装配、requestBody、`fillResponses`(显式响应、默认信封、401/403 错误补全)与 `applyOperationSecurity`(security/权限/guard/CSRF 扩展)独立阶段;生成 JSON 字段顺序与契约保持不变。

### 2.5 Scalar UI

- 采用官方 **Scalar standalone** bundle(MIT),默认固定版本 CDN 地址为 `config.DefaultScalarJSURL`(`@scalar/api-reference@1.88.2/dist/browser/standalone.js`)。
- 页面由 `apidoc.ScalarHTML` 使用 `html/template` 生成并转义,结构为 `<script id="api-reference" data-url="/openapi.json"></script>` + standalone script。
- 生产/内网可下载同一 pinned bundle 放到生成项目 `public/scalar/standalone.js`,配置 `api_docs.scalar_js_url="/scalar/standalone.js"` 自托管;框架不在仓库内嵌 4.9MB JS bundle。
- `/docs`、`/openapi.json` 为 raw 路由(绕过 Session/CSRF/限流);默认 `api_docs.enabled=false`,脚手架生成的本地 `config.toml` 开启;production 启动校验拒绝 `api_docs.enabled=true`(local/dev only)。

### 2.6 CLI

- `docs:generate` 注册于 `bootstrap.NewRootCommand`,与 `routes:list` 一样惰性 boot;`--out` 写文件(自动创建父目录),默认输出 stdout;`--format json`(当前只支持 JSON,其他格式明确报错)。
- 不支持从框架二进制 `axon` 在无业务代码时生成完整应用文档;必须在生成项目根目录用项目入口 `go run . docs:generate` 执行,以便加载业务 `Providers/Routes`。

## 3. 配置

```toml
[api_docs]
enabled = false          # 默认关闭;生成项目本地模板开启
path = "/docs"           # Scalar UI
spec_path = "/openapi.json"
ui = "scalar"            # scalar | none
scalar_js_url = "https://cdn.jsdelivr.net/npm/@scalar/api-reference@1.88.2/dist/browser/standalone.js"
title = ""               # 空 = "<app.name> API"
description = ""
```

校验(`validateAPIDocsConfig`):启用时 `spec_path` 必须以 `/` 开头且不含空白;UI 仅 `scalar`/`none`;`scalar` 模式下 `path` 也必须以 `/` 开头、`path != spec_path`,且 `scalar_js_url` 必须非空并为站内路径(拒绝 `//` 协议相对地址/反斜杠)或 `http(s)://` URL;`app.env=production` 且 `api_docs.enabled=true` 时启动失败(local/dev only)。

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-42 | API 文档 | OpenAPI 3.0.3 自研生成器(路由元数据 + DTO 反射),不做注释驱动的 swag 集成;Scalar 仅作为可替换 UI;JSON 为唯一 canonical 输出 |

## 5. 任务与验收

- 路由文档元数据 + `RouteInfo` 扩展: `router` 测试与 `apidoc` 测试。
- OpenAPI 生成: `go test ./apidoc` 覆盖路径参数、query/body/response schema、validate 映射、递归模型、安全/权限/CSRF、raw/hidden/upgrade 过滤、错误路径与 Scalar HTML 转义。
- CLI/运行时: `go test ./bootstrap -run 'TestBootstrapAPIDocs|TestDocsGenerateCommand|TestBootstrapRejectsInvalidAPIDocsConfig|TestNewRootCommandSubcommands'`。
- 生成项目: `axon new` -> `go run . docs:generate --out docs/openapi.json`、`go run . serve` -> `GET /openapi.json`、`GET /docs` 页面返回 Scalar HTML。
