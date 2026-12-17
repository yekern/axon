# 脚手架路由包与 starter 示例验收快照（2026-12-17）

> 状态：已实现｜日期：2026-12-17
> 关联代码：`scaffold/`
> 契约：[scaffold.md](../../architecture/scaffold.md) §2–§5
> 取代：无｜被取代：无

> 快照只读：记录本次模板契约调整的验收证据，不回写历史结论。

## 变更摘要

- 生成项目改用独立路由包 `app/routes`：`routes.go`（`Register`）+ `web.go`（`GET /`）+ `api.go`（`/api` 组 `GET /api/ping`、`POST /api/echo`）；删除单文件 `app/routes.go`。
- `app/providers.go` 只做业务中间件装配并调用 `approutes.Register(r)`。
- starter 示例：`internal/handlers/home.go`（`c.Render("home", nil)` → i18n 视图）、`internal/handlers/ping.go`（服务注入 + `c.BindAndValidate` 校验示例）、`internal/services/greeter.go`（构造注入示例）。
- 修复 starter 视图模板转义：`views/home.html` 正确生成 `{{define "content"}}` / `{{t "welcome"}}`（此前被脚手架自身 text/template 吞掉）；locales 增加 `validation.required`/`validation.min`。
- `make provider <Name>` 改为生成 `app/provider_<name>.go`（`package app`），追加到 `Providers` 切片即可生效。
- `/api/echo` 为公开无 cookie 演示端点，显式 `.NoCSRF()`；Bearer 鉴权 API 仍默认豁免 CSRF。

## 验收记录

| 项 | 命令 / 场景 | 实际结果 |
|---|---|---|
| 单测 | `go test ./scaffold` | `ok`；覆盖生成文件清单、`app/routes.go` 不再生成、providers 接线、web/api 路由、ping handler 校验/注入示例、`views/home.html` 模板 action 保留、`make provider` 输出路径 |
| 生成与编译 | `axon new example.com/demo` → 添加本地 `replace` → `go mod tidy` → `go build ./...` | 通过 |
| 路由清单 | `go run . routes:list` | `GET / name=web.home`、`GET /api/ping name=api.ping`、`POST /api/echo name=api.echo`、`GET /healthz`、`GET /readyz` |
| Web 渲染 | `GET /`（默认 zh） / `GET /` + `Accept-Language: en` | `200 text/html`，分别包含 `欢迎` / `Welcome` |
| API ping | `GET /api/ping?name=axon` | `200`，`{"code":0,...,"data":{"message":"hello, axon"}}` |
| API echo 校验 | `POST /api/echo` JSON `{"message":"hi"}` / `{}` | 合法 `200` 回显 `hi`；缺字段 `422`，`code=10001`，`data.message="必填字段不能为空"` |
| 静态文件 | `GET /robots.txt` | `200` |
| make 全量 | `make provider/handler/service/middleware/factory/seeder/migration/model` 后 `go mod tidy && go build ./...` | 全部生成并编译通过（`make factory` 引入 gofakeit，需再次 `go mod tidy`） |
| 服务退出 | `SIGTERM` | 正常关闭，无 panic |

## 备注

- `POST /api/echo` 无 Bearer 且无 CSRF token 时，框架默认 fail-closed 返回 403；模板示例显式 `.NoCSRF()` 仅用于该公开演示端点，真实写接口应使用 Bearer 鉴权或显式豁免并说明理由。
- 生成项目首次 `go mod tidy` 会移除未使用的 gofakeit/lancet；`make factory` 生成引用 gofakeit 的代码后需再执行一次 `go mod tidy`（既有行为，非本次回归）。
