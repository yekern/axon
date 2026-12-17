# 视图(view)与 Vite 资产管线

> 状态:已确认|日期:2026-12-17
> 关联代码:`view/`、`vite/`、`router/context_view.go`、`config/web.go`
> 契约:[view.md](../architecture/view.md)、[vite.md](../architecture/vite.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[view]
dir = "./views"            # 模板目录(html/template 文件)

[vite]
enabled = false            # 可选;默认关闭
public_dir = "./public"
build_dir = "build"          # 相对 public_dir → public/build
hot_file = "hot"             # 相对 public_dir → public/hot
```

- 视图目录不存在/无模板时,启动行为按 view 文档:生成项目已带 `views/home.html`/`prefs.html` 保证可启动;若业务不需要视图可保留或调整 `view.dir`。
- Vite 默认关闭;开启时 `hot_file` 存在视为 dev(输出 `@vite/client` + 源入口),否则读 `<public_dir>/<build_dir>/.vite/manifest.json` 做 prod 资源解析。

## 2. 渲染页面

```go
// handler
func (h *HomeHandler) Index(c *router.Context) {
    c.Render("home", map[string]any{
        "Title": "Axon",
        "Items": []string{"a", "b"},
    })
}
```

- `c.Render(name, data)` 按 `name` 寻找模板文件 `views/<name>.html`;若模板定义 `{{define "content"}}`,框架按布局约定把它套进 layout/base 模板(生成项目模板只定义 `content`,由 renderer 组装)。
- 渲染失败会记录日志并返回统一 500 信封(不把模板错误暴露给客户端)。

### 模板函数

| 函数 | 说明 |
|---|---|
| `t "msg.id" args...` | i18n 翻译(按当前请求语言) |
| `url "route.name" params` | 命名路由 URL 生成;需在路由上 `.Name("...")` |
| `csrf` | 当前 session CSRF token(用于表单隐藏字段) |
| `method_field "PUT"` | 生成隐藏 `_method`,配合 `middleware.MethodOverride` 让 HTML 表单发 PUT/PATCH/DELETE |
| `asset "path"` | 资产 URL;Vite 开启时解析 dev/prod 资源 |

示例:

```html
<form method="post" action="/prefs">
  <input type="hidden" name="_csrf" value="{{csrf}}">
  <button type="submit">Save</button>
</form>
<a href="{{url "web.prefs" nil}}">Preferences</a>
```

## 3. Vite 使用

- 开启后,模板中 `asset` / `vite` 相关入口优先读取 `<public_dir>/<build_dir>/.vite/manifest.json`(兼容 `build_dir/manifest.json` 回退)解析带 hash 的产物;dev 模式按 `hot_file` 指向的 HMR 地址加载。
- 生成项目 `public/` 已存在并由 serve 层静态 wrapper 挂载;`views/home.html`/`prefs.html` 默认不依赖 Vite,保持零构建可运行。
- 完整 manifest 读取/失效策略见 [vite.md](../architecture/vite.md)。

## 4. 示例与验证

- 生成项目:`views/home.html`、`views/prefs.html`、`internal/handlers/home.go`(`c.Render`)、`internal/handlers/home.go` 中 `Prefs` 读取 theme 渲染;`/prefs` 表单使用 `{{csrf}}`。
- 验证:`go run . serve`,浏览器/`curl` 请求 `/`(中文 `欢迎`/英文 `Welcome`)、`/prefs` 表单正常渲染。

## 5. 注意

- `html/template` 自动转义;不要用 `template.HTML` 包装未信任用户输入。
- 模板文件在启动时加载(无热重载);修改模板需重启进程(生产)或重启开发服务。
- Vite manifest 缺失/格式错误时按 vite 文档行为报错或降级,不要在生产忽略资源失败。
