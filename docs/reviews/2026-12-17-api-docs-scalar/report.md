# API 文档(OpenAPI 3 + Scalar UI)实现快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联代码:`router/route.go`、`router/router.go`、`apidoc/`、`bootstrap/apidocs.go`、`config/apidocs.go`、`scaffold/templates/`
> 契约:[api-docs.md](../../architecture/api-docs.md)、[manual/api-docs.md](../../manual/api-docs.md)、[core-architecture.md](../../architecture/core-architecture.md)、[framework-overview.md](../../architecture/framework-overview.md)

## 1. 路由文档元数据

- `router.Route` 新增 fluent 文档方法:`.Summary`、`.Description`、`.Tags`、`.Deprecated`、`.Hidden`、`.Query(model)`、`.Request(model)`、`.Response(status, description, body)`、`.Doc(RouteDocs)`。
- `RouteInfo` 新增 `Raw`、`Upgrade`、`Docs`;`.Routes()` 返回切片/响应元数据的防御性副本。
- `Router.Upgrade` 自动标记 `Upgrade=true`; raw/upgrade/hidden 路由由 generator 跳过,健康探针和文档路由不出现在 spec。

## 2. OpenAPI 3.0.3 生成器(`apidoc/`)

- 强类型 OpenAPI document 结构 + 标准 `encoding/json` 输出;不引入第三方 OpenAPI/注解依赖。
- 路径转换: `:id` / `*rest` -> `{id}` / `{rest}`,自动声明 required path 参数。
- DTO schema 反射:
  - 命名 struct 进入 `components.schemas` 并 `$ref`;递归/自引用安全;重名类型追加包名/序号。
  - 支持基本类型、指针 nullable、slice、`[]byte`(byte)、map、匿名 struct、`time.Time`(date-time)、`encoding.TextMarshaler`。
  - 支持 `json`/`form`/`query` tag、`doc`/`example` tag;匿名嵌入展开。
  - `validate` 规则映射:required、min/max/len、gte/lte/gt/lt、oneof(enum)、email/url/uuid、alpha/alphanum/numeric pattern。
- operation/security:
  - `Name()` 作为 operationId,缺省 `method_path` 并在冲突时加 `_2` 等后缀;tags 默认 `default`。
  - `.Auth()` -> bearerAuth;`.AuthOptional()` -> scheme + 匿名 `{}`;`.Guard(name)` -> `bearerAuth_<sanitized>`;`.Perm()` -> `x-required-permissions`;非安全方法未 `.NoCSRF()` -> `x-csrf-required`。
  - 统一响应信封自动包裹 `code/message/data/request_id` 及 `pagination`/`cursor` refs;auth 自动补 401,perm 自动补 403;204/304 无 body。
- `apidoc.ScalarHTML` 使用 `html/template` 转义生成 Scalar 页面(`<script id="api-reference" data-url="...">` + standalone JS)。

## 3. CLI、运行时与配置

- `bootstrap.NewRootCommand` 新增 `docs:generate`:支持 `--out <file>`(自动建父目录)、默认 stdout;`--format json`(其他格式明确报错);惰性 boot、`defer shutdownBooted()`。
- `config.APIDocsConfig` + `[api_docs]` 默认配置:
  - `enabled=false`(生成项目本地 config.toml 开启)、`path=/docs`、`spec_path=/openapi.json`、`ui=scalar|none`、`scalar_js_url` 固定版本 CDN 默认、`title`/`description`。
  - 启动校验路径/URL/UI/互斥路径;production 开启时打 warning(不拒绝启动),需关闭或网关保护。
- `finalizeRouter` 在启用时注册 raw 路由 `GET /openapi.json` 与 `GET /docs`;schema 惰性 `sync.Once` 生成缓存;不产生 Session/CSRF/限流开销。
- Scalar 资产策略:默认使用 pinned `@scalar/api-reference@1.88.2` standalone bundle;生产/离线可下载同一 bundle 到生成项目 `public/scalar/standalone.js` 并设置 `scalar_js_url="/scalar/standalone.js"`;不在仓库内嵌 4.9MB JS。

## 4. 生成项目模板与文档

- `scaffold/templates/app/routes/api.go.tmpl` 的 `/api/ping`、`/api/echo`、`/api/me` 增加完整文档元数据;web/ws 路由 `.Hidden()`。
- 新增 `scaffold/templates/internal/requests/ping.go.tmpl`(`PingQuery`)。
- `config.toml.tmpl` 新增 `[api_docs]` 本地启用配置;pinned Scalar URL 与自托管说明注释。
- 生成项目 `README.md.tmpl` 增加 `docs:generate` 命令、`/docs` + `/openapi.json` 说明与生产保护提示。
- 更新 `README.md`、`docs/README.md`、`docs/manual/README.md`、`docs/manual/configuration.md`、`docs/manual/cli-scaffold.md`、`docs/manual/getting-started.md`、`docs/architecture/{framework-overview,core-architecture,scaffold}.md`。
- 新增 `docs/architecture/api-docs.md`、`docs/manual/api-docs.md`。

## 5. 验证结果

- `go build ./...` 通过
- `go vet ./...` 通过
- `go test ./...` 37 个包全部通过
- `go test -race ./...` 37 个包全部通过
- 生成项目(`axon new example.com/docscheck` + 本地 replace + `go mod tidy`):
  - `go build ./...`、`go test ./...` 通过
  - `go run . docs:generate --out docs/openapi.json` 成功;spec 含 `/api/ping`、`/api/echo`、`/api/me`,tags/components/securitySchemes 正确,web/ws/健康探针未泄露
  - `serve` 启动后 `GET /openapi.json` 200 JSON、`GET /docs` 200 HTML
- 浏览器实测(WebKit):打开 `/docs` 后 Scalar UI 成功渲染 `Ping greeting`、`Echo message`、`Current identity`、`EchoRequest` schema 和响应信封;无 console error;请求 `/docs`、pinned Scalar CDN JS、`/openapi.json` 均 200
- 文档链接检查通过(既有 inline code 误报除外)

## 6. 已知边界

- `docs:generate` 当前仅支持 JSON(提案中的 YAML 为可选未实现);格式错误明确报错。
- `.Query(model)` 只生成 query 参数;header/cookie 参数和多 content-type request body 暂未自动生成。
- `map[string]any` / `map[string]string` 响应只能生成宽泛 object schema;需精确字段时在 `.Response` 传入 DTO struct。
- 每个状态码一个 response 文档,重复 `.Response` 后者覆盖前者。
- 生产环境的 `/docs` 与 `/openapi.json` 需要用户自行关闭或由网关/反向代理保护(启动时 warning)。
