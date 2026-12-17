# 视图渲染（view）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`view/`、`router/context_view.go`
> 契约：[framework-overview.md](framework-overview.md) §6（`ViewConfig`）
> 取代：无｜被取代：无

## 1. 需求

框架除 API 外，支持服务端渲染（SSR）的 HTML 视图，用 Go 标准库 `html/template`（自动转义、零依赖）。Gin 已有 `c.HTML()`，框架补「集中加载 + 布局约定 + 模板函数 + `c.Render` 一致性」。

## 2. 设计

```go
// view/render.go
type Renderer struct {
    tpl   *template.Template
    funcs template.FuncMap
}
func New(dir string, funcs template.FuncMap) (*Renderer, error)  // 加载目录全部 *.html/*.tmpl
func (r *Renderer) Render(w io.Writer, name string, data any) error
```

- **集中加载**：`New` 解析 `[view] dir` 下全部模板，`Render(name, data)` 按模板名执行。
- **布局**：走 Go 惯用 `{{define "base"}}…{{template "content" .}}…{{end}}` + 各页 `{{define "content"}}`，**不做 Blade 式继承引擎**（保持轻量、可调试）。
- **Context 接入**：`c.Render(name, data)`（`router/context_view.go`）——读 KV `support.ViewKey` 的 `*view.Renderer` 缓冲渲染到响应；无 renderer/渲染失败直接把 `ErrInternal` 500 信封写出（并记录错误），不依赖 Recovery。
- **模板函数**（构造 Renderer 时注册，来自各能力）：
  - `t(msgID)` → i18n 翻译当前语言（[i18n.md](i18n.md)）
  - `url(name, params)` → 具名路由 URL（[core-architecture.md](core-architecture.md) §4.4）
  - `csrf` → CSRF token 值（表单隐藏字段，[session.md](session.md)）
  - `method_field(method)` → `<input type="hidden" name="_method" value="PUT">`（[middleware.md](middleware.md) §4）
  - `asset(path)` → `public/` 静态资源路径（vite 启用时委托 [vite.md](vite.md)）
- **表单路径**：`c.Render` + [validate.md](validate.md) `BindAndValidate` + CSRF，覆盖服务端渲染表单。

## 3. 配置

```go
type ViewConfig struct {
    Dir string `mapstructure:"dir"` // 模板目录，默认 ./views
}
```

```toml
[view]
dir = "./views"
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-28 | 视图渲染 | html/template + 框架薄层（集中加载/布局约定/模板函数/c.Render）；不做 Blade 式继承引擎 |

## 5. 任务

- T33 视图渲染：`view.Renderer`（加载目录 + 模板函数 t/url/csrf/asset）+ `c.Render`。
