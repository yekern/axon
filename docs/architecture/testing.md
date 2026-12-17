# 测试（testutil）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`testutil/`（仅测试用，非运行时 Provider）
> 契约：无独立配置
> 取代：无｜被取代：无

## 1. 需求

用框架写业务后，测试要能方便地：在框架的 Context/中间件/鉴权链上发 HTTP 请求、断言统一信封、建测试库、造数据。

## 2. 选型与约定（不重造测试基础设施）

| 关注点 | 做法 |
|---|---|
| 测试运行器 | Go 标准 `testing` + `net/http/httptest`（不重造） |
| 断言 / mock | 框架 `testutil` 自带 `AssertStatus`/`AssertCode`/`JSON` 断言；不强制 mock 库，优先接口 fake，业务项目可按需自行引入 `testify` |
| 测试数据 | [factory.md](factory.md) 的 factory/faker |
| 竞态 | 收尾统一跑 `go test -race ./...`（框架自身与业务都建议） |

框架自身测试（各任务的验收线，例如 `go test ./captcha -run 'TestImage|TestVerify'`）与业务测试用**同一套** testutil——dogfooding。

## 3. testutil（框架提供）

框架只补「测试框架特有 glue」这一薄层，其余交给标准库与 testify：

### 3.1 HTTP 测试 harness

```go
// testutil/app.go + request.go
func NewApp(t *testing.T, opts ...Option) *App     // 轻量构建：router + 中间件 + 注入 stub 依赖，不 boot 全量 Provider（Go 禁止 type App 与 func App 同名）

func (a *App) GET(path string) *Request
func (a *App) POST(path string) *Request
func (a *App) PUT(path string) *Request
func (a *App) DELETE(path string) *Request

func (r *Request) WithAuth(id *support.Identity) *Request  // 直接注入身份（绕过 JWT 签发，测试不用造 token）
func (r *Request) WithHeader(k, v string) *Request
func (r *Request) WithJSON(body any) *Request
func (r *Request) Do() *Response
```

```go
// testutil/response.go
func (r *Response) AssertStatus(code int) *Response   // HTTP 状态
func (r *Response) AssertCode(code int) *Response     // 业务错误码（统一信封）
func (r *Response) JSON(v any)                        // 反序列化 body
```

- 底层 `httptest`；`WithAuth` 通过鉴权钩子直接注入 `Identity`，测试不需要构造/签发真实 JWT。
- 断言直接吃框架的 [core-architecture.md](core-architecture.md) §5 统一信封（`code`/`message`/`data`/`pagination`/`cursor`）。
- `Option`：`WithConfig`、`WithMiddleware`、`WithAuthFactory`（注入 jwt/authorizer stub）。

### 3.2 DB 测试 helper

```go
// testutil/db.go
func TestDB(t *testing.T, opts ...DBOption) *gorm.DB // sqlite 内存库 + 可选迁移；测试结束自动清理
func WithModels(models ...any) DBOption               // database.AutoMigrate
func WithMigrations(dir string) DBOption              // database.RunMigrations（goose 单文件 SQL，空目录跳过）
func WithConnection(conn config.DatabaseConnection) DBOption // 覆盖连接（需显式 Driver）
```

- 每个测试独立 sqlite 内存库（`file:testutil-<n>?mode=memory&cache=shared` 唯一命名实例；默认单连接池避免 shared-cache `SQLITE_LOCKED`），跑 [database.md](database.md) 的迁移/模型迁移，测完关闭连接丢弃。
- 配合 factory（T28）造数据；需要真实 mysql/postgres 语义的测试用显式测试库 + `TestDB` 的 `WithConnection` 指定连接（须明确 `Driver`）。

### 3.3 mock

- 框架不直接依赖 `testify/mock` 或其他 mock 库；测试优先用接口 + 小型 fake（仓库内 `testutil_test.go`、`bootstrap/*_test.go` 即此方式）。业务项目如需要可自行引入 `testify/mock`；不引入 gomock（少一套代码生成，与「不用代码生成」一致）。

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-27 | 测试 | Go `testing`+`httptest`；框架提供 `testutil`（HTTP harness + DB helper + WithAuth 注入）；mock 优先接口 fake，不强制第三方 mock 库 |

## 5. 任务

- T32 testutil：`App`/`Request`/`Response` HTTP 测试 harness（httptest 底层 + `WithAuth` 注入 + 信封断言）+ `TestDB`（sqlite 内存库 + 迁移 + 清理）；验收 `go test ./testutil -run 'TestApp|TestRequest|TestWithAuth|TestAssert|TestDB'`
