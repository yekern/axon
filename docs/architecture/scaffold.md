# 脚手架生成器（`axon new` + `axon make`）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`scaffold/`、`cmd/new.go`、`cmd/make.go`
> 契约：[framework-overview.md](framework-overview.md)
> 取代：无｜被取代：无

## 1. 需求

`axon new <module-path>` 从内嵌模板生成标准业务项目骨架：替换 module 名/应用名，产出 `main.go`、`config.toml`、`.env.example`、`go.mod`、业务 Provider/路由文件。生成的项目不复制框架代码，只 `import "github.com/yekern/axon"`，业务专注 Provider + 路由 + 服务三层。

## 2. 设计

模板用 `embed.FS` 内嵌进框架库（`scaffold/templates/`），模板随框架版本演进；`axon new` 不带参数时列出可用模板。模板内置 `config.example.toml`（全键 + 默认值注释，见 [framework-overview.md](framework-overview.md) §6），生成时复制为项目 `config.toml`——它只做发现/起始模板，运行时合并靠「代码默认值 + 部分覆盖」。

生成的业务项目结构（约定，随模板版本演进）：

```
<project>/
├── go.mod              # module = 用户传入路径
├── main.go             # bootstrap.Run(bootstrap.Options{...})
├── config.toml
├── .env.example
├── app/
│   ├── providers.go    # 业务 Provider：注册路由/命令/自定义服务
│   ├── routes.go       # 业务路由（r.GET(...).Auth().Perm(...)）
│   └── middleware.go   # 业务中间件
├── internal/
│   ├── models/         # gorm 模型
│   ├── services/       # 业务服务（构造函数注入）
│   └── handlers/       # 请求处理器
├── database/
│   ├── factories/      # 模型工厂定义（make factory 生成）
│   └── seeders/        # 数据填充（make seeder 生成）
├── locales/            # zh.toml / en.toml
├── public/             # 静态资源 + 域名验证文件（提交进 git；serve 挂到 /，含 .well-known/）
├── views/              # html/template 模板（view.md）
└── migrations/         # 版本化迁移
```

> `public/` 提交进 git（静态资源、验证文件），`storage/` 是运行时数据（git 忽略）——两者生命周期不同，故不合并。

### make 命令（文件生成）

在生成的项目目录内运行（`axon new` 之后），按约定生成单个文件，复用 `new` 的模板引擎与命名转换（lancet `strutil`）：

| 命令 | 生成文件 | 说明 |
|---|---|---|
| `axon make model <Name> --fields "name:string age:int"` | `internal/models/<name>.go` | gorm 结构体 + `gorm`/`json` tag |
| `axon make handler <Name>` | `internal/handlers/<name>.go` | 处理器骨架（含 `BindAndValidate` 入口） |
| `axon make service <Name>` | `internal/services/<name>.go` | 服务骨架（构造函数注入） |
| `axon make provider <Name>` | `app/providers/<name>.go` | Provider 装配函数骨架（`func(app *Application) error`） |
| `axon make migration <Name>` | `migrations/<ts>_<name>.sql`（goose Up/Down 单文件） | 版本化迁移 |
| `axon make middleware <Name>` | `app/middleware/<name>.go` | 中间件骨架 |
| `axon make factory <Name>` | `database/factories/<name>.go` | 模型工厂（Define 骨架 + gofakeit 填充） |
| `axon make seeder <Name>` | `database/seeders/<name>.go` | Seeder 骨架 |

- **命名转换**：`user_order` → 文件 `user_order.go`、类型 `UserOrder`（复用 lancet `strutil`）。
- **model 字段**：`--fields` 解析 `name:type` 生成字段 + tag；支持内置类型与 `time.Time`（自动补 `time` import），其它包限定类型在写文件前报错；外键/关联等复杂字段不自动生成，骨架留 TODO。
- **starter 视图**：模板自带 `views/home.html`（`{{define "content"}}`），保证新项目（默认 `view.dir=./views`）可直接启动；`make migration` 为版本号创建独占锁文件，避免并发调用产生重复 goose 版本。
- **可选后续**：`make command`（cobra 命令）、`make event`（事件+注册）、`make route`（路由片段）。
- **约束**：`make` 是**一次性文件生成**，不是编译期代码生成（不违背「不用 wire/go:generate」的非目标）；只在已生成的项目目录内运行（检测 `app/`/`internal/` 布局，否则报错）。

## 3. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-1 | 模块定位 | 脚手架生成器（框架库 + `axon new` 模板生成） |
| Q-21 | make 命令 | 文件生成：model/handler/service/provider/migration/middleware/factory/seeder 八类，复用 `new` 模板引擎 + lancet 命名转换 |

## 4. 任务

- T9 脚手架生成器：内嵌模板 + `axon new` 命令，冒烟「生成 → 编译 → 启动」
- T9b make 命令：model/handler/service/provider/migration/middleware/factory/seeder 八类生成，验收 `axon make model User --fields "name:string"` 生成可编译的 `internal/models/user.go`
