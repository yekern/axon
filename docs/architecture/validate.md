# 表单验证（validate）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`validate/`
> 契约：[framework-overview.md](framework-overview.md)
> 取代：无｜被取代：无

## 1. 需求

结构体 tag 校验 + 本地化错误消息，衔接 [i18n.md](i18n.md) 与统一响应（[core-architecture.md](core-architecture.md) §5）。

## 2. 设计

选型 `github.com/go-playground/validator/v10`——gin 自带依赖（`binding:"required"` 内部就调它）。**只用它做结构体校验，不引入 `universal-translator`/`locales`**；错误消息翻译统一走 i18n TOML，与业务错误码同一套消息源（消除两套消息源的冲突）。

```go
// validate/validate.go
type Validator struct {
    v    *validator.Validate
    i18n *i18n.Manager
}
func New(i18n *i18n.Manager) *Validator
func (v *Validator) Struct(s any) []FieldError                                 // 校验，返回字段错误
func (v *Validator) Translate(errs []FieldError, lang string) map[string]string // 字段 → i18n 本地化消息
func (v *Validator) Register(tag string, fn validator.Func, msgID string) error // 自定义规则；msgID 指向 i18n 消息

type FieldError struct {
    Field string // 字段名
    Tag   string // 规则（required/email/…）
    Param string // 规则参数
}

// Context 辅助（扩展 core-architecture.md §4）
func (c *Context) BindAndValidate(obj any) bool
// 内部：ShouldBindJSON/Form → Validate.Struct → 失败 c.FailWithData(http.ErrBadRequest, Translate(errs, c.Lang())) 返回 false
```

- **消息单一来源**：验证错误消息在 `locales/*.toml` 的 `validation.<tag>` 键（如 `validation.required`、`validation.email`），与业务错误码同源；不再维护第二套 `universal-translator` 消息。
- **多语言**：`Translate(errs, lang)` 显式传语言；`c.Lang()` 由语言解析中间件（[middleware.md](middleware.md) §1）从 `Accept-Language` 解析。
- **自定义规则**：`Register(tag, fn, msgID)`，`msgID` 即 i18n 键（如 `validation.mobile`），一次注册多语言生效。
- **失败响应**：`c.FailWithData(http.ErrBadRequest, fieldErrs)` → 422 信封，`data` 为 `{"email":"邮箱格式不正确"}`。

## 3. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-18 | 表单验证 | validator/v10（gin 自带依赖）+ i18n 消息 + `Context.BindAndValidate` |

## 4. 任务

- T24 表单验证：Validator + Translate(i18n) + 自定义规则 + `Context.BindAndValidate`，验收 `go test ./validate -run 'TestStruct|TestTranslate|TestCustom'`
