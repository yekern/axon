# Vite 资产管线（可选）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`vite/`
> 契约：[framework-overview.md](framework-overview.md) §6（`ViteConfig`）
> 取代：无｜被取代：无

## 1. 需求

SSR 应用配合现代前端构建（Vite）时：dev 用 Vite dev server 的 HMR，prod 用 hash 化产物（带版本/缓存），替代 [view.md](view.md) `asset()` 的静态路径。借鉴 Laravel Go 的 `go.laravel.com/vite`（hot-file 检测 + manifest 解析）。

## 2. 设计

```go
// vite/vite.go
type Vite struct {
    publicDir string
    buildDir  string
    hotFile   string
}
func New(cfg ViteConfig) *Vite
func (v *Vite) IsHot() bool                          // public/hot 存在 = dev server 运行
func (v *Vite) Tags(entries ...string) template.HTML // dev: HMR client + dev server 脚本；prod: manifest hash 标签
```

- **dev 模式**：`public/hot` 文件存 dev server 地址（如 `http://localhost:5173`），`Tags` 注入 `@vite/client`（HMR）+ 指向 dev server 的 `<script type="module">`。
- **prod 模式**：读 `.vite/manifest.json`（或 `manifest.json`），解析 entry → hash 文件名 → 依赖图，生成 `<link rel="stylesheet">` / `<link rel="modulepreload">` / `<script type="module">`。
- **与 view 联动**：`asset()` 模板函数（[view.md](view.md)）在 vite 启用时委托给 `Vite.Tags`，禁用时回退静态路径。
- **CSP/SRI（扩展，首版后置）**：CSP nonce + SRI integrity。

## 3. 配置

```go
type ViteConfig struct {
    Enabled   bool   `mapstructure:"enabled"`    // 默认 false（纯 API 项目不开）
    PublicDir string `mapstructure:"public_dir"` // 默认 ./public
    BuildDir  string `mapstructure:"build_dir"`  // vite build.outDir，默认 build
    HotFile   string `mapstructure:"hot_file"`   // 相对 public_dir，默认 hot
}
```

```toml
[vite]
enabled = false
public_dir = "./public"
build_dir = "build"
hot_file = "hot"
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-30 | Vite 资产管线 | 可选组件（默认关）：dev 走 hot-file 检测 HMR、prod 读 manifest hash；替代 asset() 静态路径 |

## 5. 任务

- T35 Vite 资产管线：`Vite.IsHot/Tags`（hot 检测 + manifest 解析 + 依赖图）+ `asset()` 委托。
