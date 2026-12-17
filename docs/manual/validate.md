# 表单验证(validate)

> 状态:已确认|日期:2026-12-17
> 关联代码:`validate/`、`router/context_validate.go`、`config/i18n.go`
> 契约:[validate.md](../architecture/validate.md)
> 取代:无|被取代:无

## 1. 配置

验证器无独立配置段;错误消息走 `[i18n]` 语言包:

```toml
[i18n]
default = "zh"
languages = ["zh", "en"]
dir = "./locales"
```

- validator 由 bootstrap 创建并注入 `Context`(带字段级翻译器);`app.Validator()` 可获取手动使用。
- 错误消息键约定:`validation.required`、`validation.min`、`validation.max`、`validation.email` 等;在 `locales/<lang>.toml` 中维护。生成项目已带 `required`/`min`/`max`/`email` 示例。

## 2. 请求绑定 + 校验(推荐)

```go
// internal/requests/echo.go(示例;生成模板当前只含 Message,Email 为可选扩展)
type EchoRequest struct {
    Message string `json:"message" form:"message" validate:"required,min=1,max=200"`
    Email   string `json:"email" form:"email" validate:"omitempty,email"`
}

func (r *EchoRequest) Bind(c *router.Context) bool {
    return c.BindAndValidate(r)
}

// handler
func (h *Handler) Echo(c *router.Context) {
    var in requests.EchoRequest
    if !in.Bind(c) {
        return // BindAndValidate 已写入 422/413 统一错误信封
    }
    c.Success(map[string]any{"echo": in.Message})
}
```

行为:

- `c.BindAndValidate(obj)`:
  - `ShouldBind` 失败(JSON 格式/类型错误/body 超限)→ 超限返回 413 `ErrPayloadTooLarge`,其他返回 422 `ErrBadRequest`(框架 `ErrBadRequest` 统一映射 422);
  - 字段校验失败 → 422 统一错误信封 `code=10001`,`data` 为 `字段名 -> 本地化消息`(按当前 `c.Lang()` 翻译);
  - 成功返回 `true`。
- 生成:`axon make request CreateUser --fields "email:string name:string"` -> `internal/requests/create_user.go`(自动 `validate:"required"`,支持 `time.Time` 自动补 import)。

## 3. 手动校验

```go
v := app.Validator()
errs := v.Struct(in) // []validate.FieldError;len==0 表示通过
if len(errs) > 0 {
    c.FailWithData(http.ErrBadRequest, v.Translate(errs, c.Lang())) // 字段名 -> 本地化消息,HTTP 422
    return
}
```

自定义规则:

```go
app.Validator().Register("mobile_cn", func(fl validator.FieldLevel) bool {
    s, ok := fl.Field().Interface().(string)
    return ok && len(s) == 11 && strings.HasPrefix(s, "1")
}, "validation.mobile_cn") // 第三个参数为 i18n 消息键;locales 中添加对应文案
```

然后字段写 `validate:"mobile_cn"`。

## 4. 示例与验证

- 生成项目:`internal/requests/echo.go` + `internal/handlers/ping.go`(`POST /api/echo`);`examples/validation.go` 展示 tag 写法。
- 验证(先启动 `go run . serve`):
  ```bash
  curl -s -X POST http://127.0.0.1:8080/api/echo -H 'Content-Type: application/json' -d '{}'
  # 422 {"code":10001, ..., "data":{"message":"必填字段不能为空"}}
  curl -s -X POST http://127.0.0.1:8080/api/echo -H 'Content-Type: application/json' -d '{"message":"hi"}'
  # 200 {"code":0, ..., "data":{"echo":"hi"}}
  ```

## 5. 注意

- `form` 标签用于 `application/x-www-form-urlencoded`/multipart;JSON 请求用 `json` 标签。
- 绑定失败时 `BindAndValidate` 已写响应,业务 handler 直接 `return`,不要再次 `c.Fail`。
- 校验失败字段键名使用 Go 字段名或 tag 名以 validator 实现为准;前端可统一展示 `data` 的每个值。
