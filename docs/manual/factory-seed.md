# 工厂与数据填充(factory / seed)

> 状态:已确认|日期:2026-12-17
> 关联代码:`factory/`、`seed/`、`bootstrap/seed.go`、`database/{factories,seeders}`
> 契约:[factory.md](../architecture/factory.md)
> 取代:无|被取代:无

## 1. 配置

无独立配置段;`seed` 命令使用 `app.env`:

- `local/dev`:允许直接执行;
- `production`:拒绝执行,除非显式传 `--force`(用于初始种子/紧急修数,谨慎使用)。

## 2. 定义模型工厂

工厂通常放生成项目 `database/factories/<name>.go`(`package factories`,由 `app/providers.go` blank import 触发 `init` 注册):

```go
package factories

import (
    "github.com/brianvoe/gofakeit/v7"
    "github.com/yekern/axon/factory"
    "example.com/demo/internal/models"
)

func init() {
    factory.Define("posts", func(f *gofakeit.Faker) models.Post {
        return models.Post{
            Title:   f.Sentence(4),
            Content: f.Paragraph(2, 4),
        }
    }).State("published", func(p models.Post) models.Post {
        // 可定义命名状态(如已发布/草稿)
        p.Title = "Published: " + p.Title
        return p
    })
}
```

`axon make factory Article` 生成的骨架默认以 `map[string]any` 作为模型类型(带 TODO 注释);把类型替换为你的 `models.Article` 并补齐字段即可（starter 已有 `database/factories/post.go`,重复 `Post` 会被拒绝覆盖）。

## 3. 使用工厂

```go
// 仅构造(不落库)
post := factory.Make[models.Post]("posts")
post = factory.Make[models.Post]("posts", factory.WithState("published"))
post = factory.Make[models.Post]("posts",
    factory.WithOverrides(func(p models.Post) models.Post { p.Title = "指定标题"; return p }),
    factory.WithSeed(42), // 可复现随机序列
)

// 创建到数据库
created := factory.Create[models.Post]("posts", app.DB())

// 批量创建
list := factory.Count[models.Post]("posts", 10, app.DB())
```

泛型参数 `T` 必须与 `Define` 时一致;`WithOverrides` 在随机生成后套用,`WithState` 按注册顺序套用命名状态。

## 4. 定义与执行 Seeder

生成项目已提供可运行的 starter:`database/seeders/post.go` 注册 `"posts"` seeder,`app/providers/app.go` 的 `AppServiceProvider` 在启动时调用 `seeders.Bind(app)` 显式装配 seeder registry;执行 `go run . seed` 会通过 `"posts"` 工厂写入 2 条 `models.Post`(需先 `go run . migrate`)。

`seed.Seeder` 接口只有 `Run(ctx context.Context) error`;新增 seeder 遵循同样的包级 `DB` 约定:

```go
package seeders

import (
    "context"
    "errors"

    "github.com/yekern/axon/factory"
    "github.com/yekern/axon/seed"
    "gorm.io/gorm"

    "example.com/demo/internal/models"
)

// DB 由 app/providers.go 的 provider 注入(app.DB())。
var DB *gorm.DB

type PostSeeder struct{}

func (s *PostSeeder) Run(ctx context.Context) error {
    // 建议保持幂等(例如按标题/唯一键 upsert,或清空后重建)
    if DB == nil { return errors.New("post seeder: DB not injected") }
    factory.Count[models.Post]("posts", 2, DB.WithContext(ctx))
    return nil
}

func init() {
    seed.Register("posts", &PostSeeder{})
}
```

生成项目已在 `app/providers/app.go` 提供 `AppServiceProvider` 完成同样的装配:

```go
func (AppServiceProvider) Register(app *axon.Application) error {
    appfactories.Bind(app)
    appseeders.Bind(app)
    apppolicies.Bind(app)
    return nil
}
```

执行:

```bash
go run . seed                # 运行全部已注册 seeder(按注册顺序)
go run . seed --only posts   # 只运行指定 seeder;多个已注册 seeder 用逗号:--only a,b
go run . seed --force        # production 下允许执行
```

- `seed.Register` 同名注册会原位替换(保持顺序);空名或 nil 会 panic;未知 seeder 名会在执行任何 seeder 前报错。
- 某个 seeder 返回 error 会中止后续 seeder 并包装 seeder 名返回。
- `axon make seeder Article` 生成 `database/seeders/article.go` 骨架(`seed.Register` + 空 `Run`);starter 已有 `database/seeders/post.go`,同名 `Post` 会被拒绝;按业务补运行逻辑。

## 5. 示例与验证

- `go test ./factory ./seed` 覆盖定义/Make/Create/Count/State/Override、注册与运行、`--only`、production 无 `--force` 拒绝。
- 生成项目依赖 `gofakeit/v7`;若首次 `go mod tidy` 移除了未使用的 gofakeit,运行 `axon make factory` 生成依赖后需再执行一次 `go mod tidy`。

## 6. 注意

- 不要在生产无意执行 `migrate:fresh` 或 seeder;生产 seed 需显式 `--force`。
- `factory.Create` 会调用 gorm `Create` 触发模型 `BeforeCreate`(雪花 ID 等);确保已迁移对应表。
- seeder 中访问 app 单例推荐通过包级变量/provider 注入,不要依赖隐藏全局 Application。
