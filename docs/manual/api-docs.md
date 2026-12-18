# API 文档(OpenAPI + Scalar)

> 状态:已确认|日期:2026-12-17
> 关联代码:`router/route.go`、`apidoc/`、`bootstrap/apidocs.go`、`config/apidocs.go`、`scaffold/templates/app/routes/api.go.tmpl`、`scaffold/templates/internal/requests/ping.go.tmpl`
> 契约:[api-docs.md](../architecture/api-docs.md)、[core-architecture.md](../architecture/core-architecture.md) §5.1
> 取代:无|被取代:无

Axon 内置 OpenAPI 3.0.3 文档生成器,文档元数据直接写在路由链上(单一事实源),UI 采用 **Scalar**。不需要第三方注释工具、Node 构建或运行时反射扫描源码。

## 1. 给路由补文档

在生成项目 `app/routes/api.go` 中链式调用:

```go
api.GET("/ping", ping.Ping).Name("api.ping").
	Summary("Ping greeting").
	Tags("api").
	Query(requests.PingQuery{}).
	Response(200, "Greeting message", map[string]string{})

api.GET("/me", auth.Me).Auth().Name("api.me").
	Summary("Current identity").
	Tags("api").
	Response(200, "Authenticated identity", support.Identity{})

api.POST("/echo", ping.Echo).NoCSRF().Name("api.echo").
	Summary("Echo message").
	Request(requests.EchoRequest{}).
	Response(200, "Echoed message", map[string]string{})
```

| 方法 | 作用 | 备注 |
|---|---|---|
| `.Summary("...")` / `.Description("...")` | operation 摘要/详细说明 | |
| `.Tags("users", "admin")` | OpenAPI tags | 可多次调用;未设置默认 `default` |
| `.Deprecated()` | 标记接口废弃 | JSON `deprecated:true` |
| `.Hidden()` | 从文档中隐藏(HTML 页/特殊接口) | 与 `.Raw()`、WebSocket `.Upgrade()` 路由一起自动跳过 |
| `.Query(model)` | query 参数模型(strct 零值) | 字段用 `query` / `form` / `json` tag;`validate:"required"` 映射 required |
| `.Request(model)` | JSON 请求体模型(strct 零值) | 固定生成 `application/json` |
| `.Response(status, description, body)` | 响应文档 | `body` 为响应 `data` 的类型零值;可多次调用;状态 204/304 不带响应体;`status>=400` 且 `body=nil` 使用通用错误信封 |
| `.Doc(router.RouteDocs{...})` | 批量设置以上元数据 | 需要动态构造时使用 |

自动推导:

- 路径参数: Gin 风格 `/users/:id`、`/files/*rest` 自动转换为 OpenAPI `/users/{id}`、`/files/{rest}`,声明 required path 参数。
- 认证与权限: `.Auth()` -> `security: [{bearerAuth: []}]`;`.AuthOptional()` 允许匿名;`.Guard("admin")` -> `bearerAuth_admin`;`.Perm("user:read")` -> `x-required-permissions`;未 `.NoCSRF()` 的非安全方法 -> `x-csrf-required: true`。组级 `.Auth()/.AuthOptional()/.Guard()` 会继承到组内路由,生成的文档元数据与路由级声明一致。
- 响应信封: 统一包裹 `code/message/data/request_id`,并引用标准 `pagination`、`cursor` schema;`.Auth()` 自动补 401,`.Perm()` 自动补 403。
- 未写任何文档元数据的普通路由仍会生成基础 operation(operationId 为 `method_path`),便于渐进补齐。

## 2. DTO struct 与 tag 规则

Schema 由 Go struct 反射生成:

```go
type CreateUserRequest struct {
	Name      string    `json:"name" validate:"required,min=2,max=50" doc:"Display name" example:"Alice"`
	Email     string    `json:"email" validate:"required,email"`
	Age       *int      `json:"age,omitempty" validate:"gte=0,lte=150"` // 指针 -> nullable:true
	Roles     []string  `json:"roles" validate:"max=5"`
	CreatedAt time.Time `json:"created_at"` // string + format: date-time
}
```

支持的映射:

| 类型/tag | OpenAPI schema |
|---|---|
| `string` / `bool` / int/uint / float | `type:string` / `boolean` / `integer`(int32/int64)/ `number`(float/double);uint 带 `minimum:0` |
| `time.Time` / `[]byte` | `string` + `format:date-time` / `format:byte`(base64) |
| `[]T` / `map[string]T` | `array` + `items` / `object` + `additionalProperties` |
| 命名 struct | `$ref: #/components/schemas/<Type>`;递归/自引用安全 |
| `json:"-"` | 忽略字段 |
| `json:"name,omitempty"` | 属性名 `name` |
| `doc:"..."` / `example:"..."` | `description` / `example` |
| `validate:"required"` | schema `required` 数组包含该字段 |
| `min`/`max`/`len` | string: minLength/maxLength;number: minimum/maximum;array: minItems/maxItems;object: minProperties/maxProperties |
| `gte`/`lte`/`gt`/`lt` | numeric/string 长度边界 |
| `oneof="a b c"` | `enum` |
| `email` / `url` / `uuid` | `format: email` / `uri` / `uuid` |
| `alpha` / `alphanum` / `numeric` | 常用 pattern |

Query 参数示例(见 `internal/requests/ping.go`):

```go
type PingQuery struct {
	Name string `form:"name" query:"name" json:"name,omitempty" doc:"Optional name to greet"`
}
```

Query 字段名优先级:`query` tag > `form` tag > `json` tag > Go 字段名;`validate:"required"` 决定参数 required。Query model 必须是 struct(或指向 struct 的指针)。

## 3. 命令与运行时端点

生成项目内执行(会加载真实 Providers/Routes;需要配置的 DB/Redis 可用):

```bash
# 生成 OpenAPI 3.0.3 JSON 到文件(自动创建父目录)
go run . docs:generate --out docs/openapi.json

# 输出到 stdout
go run . docs:generate

# 不支持的格式会直接报错(当前只支持 json)
go run . docs:generate --format yaml
```

前端/文档 UI 由配置 `[api_docs]` 控制(生成项目 `config.toml` 已在 local 模板中开启):

```toml
[api_docs]
enabled = true # local/dev only;production 启动校验强制 false
path = "/docs" # Scalar UI
spec_path = "/openapi.json" # OpenAPI JSON
ui = "scalar" # scalar | none
scalar_js_url = "https://cdn.jsdelivr.net/npm/@scalar/api-reference@1.88.2/dist/browser/standalone.js"
title = "" # 空 = "<app.name> API"
description = ""
```

启动 `go run . serve` 后:

- `GET /openapi.json` -> OpenAPI 3.0.3 JSON(内容类型 `application/json`)
- `GET /docs` -> Scalar API Reference 页面(读取 `/openapi.json`)
- 两个路由为 raw 路由,不创建 Session/Cookie、不经过 CSRF/限流,也不会出现在自身 spec 中。

**Scalar UI 说明**:默认指向固定版本的官方 standalone bundle;页面由 `apidoc.ScalarHTML` 使用 `html/template` 转义生成。生产或内网环境建议下载同一 pinned 版本到 `public/scalar/standalone.js`,并把配置改为:

```toml
scalar_js_url = "/scalar/standalone.js"
```

`public/` 由 `serve` 挂载到 `/`,因此无需额外注册静态路由。`api_docs` 仅用于 local/dev;production 启动校验会拒绝 `api_docs.enabled=true`(避免完整的接口地图匿名暴露),生产环境请保持 `enabled = false`。

## 4. 配置校验

启用 `api_docs.enabled=true` 时启动期校验:

- `spec_path` 必须以 `/` 开头且不含空白;`ui="scalar"` 时 `path` 也必须以 `/` 开头且 `path != spec_path`。
- `ui` 只能是 `scalar` 或 `none`。
- `app.env=production` 时 `api_docs.enabled=true` 直接启动失败(`api_docs.enabled must be false in production (local/dev only)`)。
- `ui="scalar"` 时 `scalar_js_url` 必填,且必须是站内路径(拒绝 `//` 协议相对地址与反斜杠)或 `http(s)://` URL。
- 若文档路径与既有路由冲突,`validateRoutes` 会在启动期报重复路由错误。

## 5. 边界与约定

- 只描述 JSON API;HTML 页面(`c.Render`)和 WebSocket upgrade 路由请使用 `.Hidden()` 或依赖 `.Upgrade` 自动跳过。
- `map[string]any` / `map[string]string` 等响应只能生成宽泛的 object schema;需要精确字段请在 `.Response(...)` 中传入 DTO struct。
- 每个状态码只生成一个 response 文档;重复调用 `.Response` 时后者覆盖前者(保持最后声明)。
- 统一响应信封由框架自动添加;不要在 `.Response` 的 `body` 中再传整个 `http.Response`。
- `docs:generate` 和运行时 `/openapi.json` 使用同一份 `Routes()` 元数据;修改路由/请求 DTO 后重新生成文件即可同步。
- `.Query(model)` 当前只生成 query 参数;header/cookie 参数与多 content-type 请求体暂不自动生成,可在后续扩展或通过路由文档补充。
- OpenAPI 默认版本为 3.0.3(Scalar 同时兼容 3.1;升级前确认下游 codegen/validator)。

## 6. 验证

```bash
go test ./apidoc ./bootstrap ./router
go run . docs:generate --out docs/openapi.json
go run . serve # 然后访问 /docs 与 /openapi.json
```
