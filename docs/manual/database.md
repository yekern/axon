# 数据库、模型、Repository 与迁移

> 状态:已确认|日期:2026-12-17
> 关联代码:`database/`、`bootstrap/migrate.go`、`app_db.go`
> 契约:[database.md](../architecture/database.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[app]
id_strategy = "snowflake"      # snowflake(默认) | auto(数据库自增)
snowflake_node = 1             # 多实例必须不同(0..1023)

[database]
default = "main"

[database.connections.main]
driver = "sqlite"              # mysql | postgres | sqlite
database = "storage/app.db"    # sqlite 文件(位于 ./storage,与 local 对象根 ./storage/objects 分离);mysql/postgres 为库名
# host = "127.0.0.1"
# port = 3306                  # postgres 默认 5432
# username = "root"
# password = "secret"
max_open_conns = 100
max_idle_conns = 10
conn_max_lifetime = 3600       # 秒
log_level = "warn"             # 覆盖 [log] gorm_level
# [database.connections.main.params]
# charset = "utf8mb4";parseTime=True;loc=Local 为 mysql 默认
# sslmode = "disable"          # postgres 默认
```

- SQLite 驱动可选:仅当构建启用 CGO(`CGO_ENABLED=1`)时编译;默认 `axon build` 使用 `CGO_ENABLED=0`,不会链接 SQLite(适合 MySQL/PostgreSQL 与交叉编译),运行时使用 sqlite 配置会返回 `sqlite driver requires cgo`。需要 SQLite 时使用 `axon build --cgo` 或 `CGO_ENABLED=1 go build .`(本机需 C 编译器)。
- 多数据源:定义 `[database.connections.reporting]` 等额外连接;`app.DB("reporting")` 获取。
- `app.env=production` 时禁止启动时 `AutoMigrate`,只允许版本化 `migrate` 命令。`database.AutoMigrate(db, ...)` 优先使用该连接绑定的 `database.Scope.Env`(由 `bootstrap`/`Manager.SetScope`/`ApplyScope` 应用),无 scope 时回退进程级 `database.CurrentEnv` 兼容值;不同 Application scope 的 env 互不覆盖。
- `database.Scope` 同时携带所属 Application 的 `Cipher`(T89);bootstrap 将 `app.Cipher()` 绑定到连接,`crypt.Encrypted` 字段的 GORM 写入优先使用该 scope cipher,多 Application 不同 `app.key` 并发读写互不串扰;未绑定 scope 的连接保留 `crypt.Default()` 兼容回退。
- 密码等敏感值会经 logger `Mask` 脱敏;不要在业务日志里打印完整 DSN。

## 2. 模型

```go
package models

import (
    "github.com/yekern/axon/crypt"
    "github.com/yekern/axon/database"
)

type Post struct {
    database.Model // uint64 雪花 ID(或 auto)、CreatedAt/UpdatedAt、软删 DeletedAt
    Title   string `gorm:"size:200;not null" json:"title"`
    Content string `gorm:"type:text" json:"content"`
    Secret  crypt.Encrypted `gorm:"type:text" json:"-"` // AES-GCM 加密存储
}

// 需要 UUID 主键时用 database.UUIDModel(独立于 id_strategy)
type ApiKey struct {
    database.UUIDModel
    Token string `gorm:"uniqueIndex"`
}
```

生成:`axon make model Article --fields "title:string content:string published_at:time.Time"`(自动补 `time` import;其它包限定类型会报错;starter 已有 `Post` 模型,不要重复生成同名文件)。

## 3. Repository

`database.Repository[T]` 封装常用 CRUD/分页/软删/事务,复杂查询用 `repo.DB()` 走 gorm 原生 DSL。

```go
type PostRepository struct {
    *database.Repository[models.Post]
}
func NewPostRepository(db *gorm.DB) *PostRepository {
    return &PostRepository{Repository: database.NewRepository[models.Post](db)}
}

repo := NewPostRepository(app.DB())

// 创建/查询/更新/删除
ctx := context.Background()
post := &models.Post{Title: "Hello"}
err := repo.Create(ctx, post)
var found models.Post
err = repo.FirstByID(ctx, post.ID, &found)
err = repo.First(ctx, &found, "title = ?", "Hello")
var list []models.Post
err = repo.Find(ctx, &list, "title LIKE ?", "H%")
total, err := repo.Count(ctx, "title LIKE ?", "H%")
post.Title = "Updated"
err = repo.Update(ctx, post)
err = repo.Delete(ctx, post)       // 软删
err = repo.Restore(ctx, post.ID)   // 恢复软删
err = repo.ForceDelete(ctx, post.ID) // 物理删除(参数绑定)

// offset/page 分页（管理后台/需要 total）
// Where/Like 的键、Order 的排序项、Preload 的关联名必须为合法标识符
// （列名/table.column/关联路径 + ASC|DESC）；原始 SQL 表达式会被拒绝，需走 repo.DB()
// Page 默认 1，PageSize 默认 20、上限 100（超限截断）；每次都会执行 COUNT 取 Total。
res, err := repo.List(ctx, database.Query{
    Page: 1, PageSize: 20, Order: "id DESC, created_at DESC",
    Where: map[string]any{"status": "published"},
    Like:  map[string]string{"title": "H"},
})

// cursor/keyset 分页（信息流/大表；无 Offset 漂移、默认不执行 COUNT）
// Order 支持列 + ASC/DESC；缺少主键时自动追加主键作为 tie-breaker（方向跟随最后一项）。
// 排序字段需非 NULL 且分页期间保持稳定；Where/Like/WithTrashed 必须与上一页一致。
// 游标绑定规范化过滤签名：改过滤/排序返回 invalid cursor 错误；Preload 不影响行集，不参与签名。
// v1 游标已拒绝（unsupported cursor version），升级后从首页重新分页。
cursorRes, err := repo.ListCursor(ctx, database.CursorQuery{
    Limit:        20,                 // 默认 20，上限 100
    Cursor:       "",                 // 首页传空；下一页传上一页的 NextCursor
    Order:        "created_at DESC",  // 自动变为 created_at DESC, id DESC
    Where:        map[string]any{"status": "published"},
    IncludeTotal: false,              // true 时额外 COUNT 并填充 Total *int64
})
// cursorRes.Items / cursorRes.HasMore / cursorRes.NextCursor / cursorRes.Total(nil 或 *int64)
// 需要 limit/offset 的裸 GORM 复杂查询仍可用 repo.DB().Offset(...).Limit(...).Find(&rows)

// 事务:ctx 透传给嵌套 Repository 调用会自动复用同一事务
err = repo.Transaction(ctx, func(txCtx context.Context) error {
    if err := repo.Create(txCtx, post); err != nil { return err }
    return nil
})
```

## 4. 路由参数绑定

```go
func (h *Handler) Update(c *router.Context) {
    var post models.Post
    if err := router.BindByID(c, h.repo, "post", &post); err != nil {
        c.Fail(err) // *axonhttp.Error(404/500),内部错误携带 cause
        return
    }
    // ...
}
```

`router.BindByID[T](c *router.Context, repo *Repository[T], param string, dest *T) *axonhttp.Error` 在 router 适配层读取 `:param` 并调用数据层纯 API `database.BindByID(ctx, repo, id, dest)`;缺失参数/记录映射 404,其它数据库错误映射内部错误副本(保留 cause,不泄露客户端)。

兼容说明:旧 `database.FromRoute[T](gc database.RouteContext, repo, param, dest) *axonhttp.Error` 仍可用并保持相同 404/内部错误语义(返回类型与 `*axonhttp.Error` 别名兼容),但已标记 Deprecated;`database` 包不直接依赖 gin 或 `axon/http`,需要 `context.Context + Param(key)` 的 neutral 接口即可,新代码请使用 `router.BindByID`。也支持 `c.MustGet`/手动 `ParamInt64`。

## 5. 迁移(command 与 CLI)

```bash
go run . migrate                 # 执行 database/migrations/*.sql 中的 -- +goose Up
go run . migrate:rollback        # 回滚最近一次(-- +goose Down)
go run . migrate:status          # 查看状态
go run . migrate:fresh           # 清库重建(production 需 --force,开发慎用)
```

- 迁移文件由 `axon make migration CreatePosts` 生成单文件 goose 格式:`-- +goose Up` / `-- +goose Down`;版本号毫秒时间戳 + 锁文件防并发冲突。
- 生成项目自带 starter 迁移 `00001_create_posts.sql`;业务表用 `axon make migration` 添加后执行 `go run . migrate`。
- `database.EnsureDatabaseQueueTable` / cache database 表由迁移管理(见各自文档)。

## 6. 生成项目的 starter 数据库链路

生成项目已带完整可运行示例:
- `internal/models/post.go`:`Post` 嵌入 `database.Model`
- `internal/repositories/post.go`:`PostRepository` 包装 `database.Repository[models.Post]`,构造器接收 `*axon.Application`
- `database/migrations/00001_create_posts.sql`:goose Up/Down 建表
- `database/factories/post.go`:注册 `"posts"` 工厂 + `draft` state
- `database/seeders/post.go`:注册 `"posts"` seeder;`app/providers/app.go` 的 `AppServiceProvider` 调用 `seeders.Bind(app)` 装配到 Application-scoped 注册表
- `examples/database.go`:`CreatePostDemo` 演示经 Repository 写入

```bash
go run . migrate    # 建 post 表
go run . seed       # 运行 PostSeeder,写入 2 条
# 在代码中调用 examples.CreatePostDemo(app, ctx, "title", "body")
```

> 框架 GORM 配置使用 `SingularTable: true`:`Post` 对应表名 `post`(不是 `posts`);`"posts"` 只是 factory/seeder 的注册名。

## 7. 示例与验证

- 生成项目:`examples/crypto.go` 的 `SecretRecord` 演示 `crypt.Encrypted`;`examples/database.go` 演示 Repository;`axon make model`/`axon make migration`/`axon make repository` 生成模型、迁移与仓储。
- 测试:`go test ./database`(adapter、repository、迁移、DSN、软删、雪花 node);业务集成测试用 `testutil.TestDB`(sqlite 内存,见 [testing.md](testing.md))。SQLite 测试需要本机开启 CGO(默认 `go test` 可用);`CGO_ENABLED=0` 下仅验证 sqlite 返回 `requires cgo` 且可用于纯 Go 交叉构建校验。

## 8. 注意

- `Repository.Delete` 为软删(需要模型嵌入 `database.Model`);`ForceDelete` 物理删除。
- 多实例部署必须设置独立 `snowflake_node`,否则同毫秒 ID 可能冲突。
- gob/缓存/队列等自定义值需自行注册;数据库字段类型变更通过新迁移文件,不修改已执行迁移。
