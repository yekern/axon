# 数据访问（database + redis + 迁移）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`database/`、`support/`
> 契约：[framework-overview.md](framework-overview.md) §6（`DatabaseConfig`/`RedisConfig`）
> 取代：无｜被取代：无

## 1. gorm 装配与多数据源

- **DSN 由框架按 driver 生成**：每个连接只配 `host/port/database/username/password`（sqlite 只填 `database`=文件路径），**不手写 DSN**；`params` 提供驱动专属参数覆盖（mysql 默认 `charset=utf8mb4&parseTime=True&loc=Local`，postgres 默认 `sslmode=disable`）。`parseTime=True` + `loc=Local` 尊重 [framework-overview.md](framework-overview.md) §6 的 `app.timezone`。
- **命名策略**：`NamingStrategy{SingularTable: true, TablePrefix: ""}`——表名单数（`User` → `user`）；表前缀默认空，确需前缀在装配期代码设置 `TablePrefix`（不进配置文件）。
- **多数据源 Manager**：`[database]` 支持多个命名连接（`default` + `connections.*`），`database.Manager` 持有全部连接、懒实例化、`Validate` 校验并预热全部连接：

```go
// database/manager.go
type Manager struct {
    defaultName string
    conns       map[string]*gorm.DB
}
func (m *Manager) DB(name ...string) *gorm.DB // 无参取默认；未知名 panic（Boot 已校验全部连接）
func (m *Manager) Default() *gorm.DB
func (m *Manager) Names() []string
func (m *Manager) Close() error               // 优雅关闭全部连接
```

- **装配**：`database` Provider 读 `[database]`，为每个连接按 driver 拼 DSN、建 gorm 实例（连接池 `max_open_conns`/`max_idle_conns`/`conn_max_lifetime`），日志桥接 zap（`log_level`，见 [logger.md](logger.md)）；直接构造 `database.NewManager` 并 `app.SetDatabase`——`Application.DB(name ...string)` 取默认/命名连接，`Application.Database()` 取 Manager。
- **读写分离（扩展，首版后置）**：单连接可挂 `replicas`，用 gorm `dbresolver` 插件把读路由到副本；不在首版范围。
- **SQL 安全**：业务一律参数化查询（`Where("x = ?", v)`）；确需原生 SQL 走 `db.Raw` 且参数化，禁止字符串拼接。慢查询经 gorm 适配器 Warn。
- **查询超时**：所有 DB 操作经 `WithContext(ctx)`，请求/任务取消时中断。

## 2. gorm 二次封装（约定优先 + Model + Repository）

### 2.1 约定优先（减少 tag，而非替换 tag）

gorm 本身约定优先，框架把这些约定**定死并文档化**，让大多数模型零 tag；偏离约定才写 tag：

| 维度 | 约定（零 tag） | 偏离时写 tag |
|---|---|---|
| 列名 | snake_case(字段名)：`UserName` → `user_name` | 列名不同 → `column:` |
| 类型 | Go 类型映射：`string`→varchar(255)、`uint64`→bigint unsigned、`time.Time`→datetime、`bool`→bool | 精确控制 → `type:decimal(10,2)`、`size:100` |
| 主键 | 继承 `database.Model.ID` | 自定义 → `primaryKey` |
| 外键 | `UserID` 命名约定自动识别（`BelongsTo`）；`has many` 靠 `[]Order` + `Order.UserID` | 非约定命名 → `foreignKey:`/`references:` |
| 索引 | 无 | `index` / `uniqueIndex` |
| 空值 | 可空（指针或 `sql.Null*`） | `not null` / `default:` |

**关联定义（tag 最小化）**：

| 关联 | tag 量 | 写法 |
|---|---|---|
| BelongsTo | 零 | `UserID uint` + `User User`（约定自动识别外键/引用） |
| HasOne / HasMany | 零 | `Profile Profile` / `Orders []Order` + 对方 `UserID` |
| ManyToMany | 一个 | `Tags []Tag \`gorm:"many2many:user_tags"\``（gorm 靠它区分多对多，无法省） |
| 自定义外键名 | 保留 | 不按 `XxxID` 命名 → `foreignKey:`/`references:` |
| 多态 | 保留 | `gorm:"polymorphic:Owner"`（罕见） |
| FK 约束（CASCADE/RESTRICT） | 移到迁移 | 约束属 schema，写版本化迁移 SQL，不写 tag |

**诚实边界**：完全去掉 tag 只能靠代码生成（ent / gorm-gen），与本框架「不用代码生成」的非目标冲突，故保留「约定优先、标签兜底」。常见关联零 tag、多对多一个 tag、FK 约束下沉迁移，已到 gorm 的极限；彻底零 tag 需换代码生成型 ORM（另立能力评审）。

### 2.2 Model 基类

```go
// database/model.go
type Model struct {
    ID        uint64         `gorm:"primaryKey" json:"id"`
    CreatedAt time.Time      `json:"created_at"`
    UpdatedAt time.Time      `json:"updated_at"`
    DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`   // 软删除内建
}

func (m *Model) BeforeCreate(tx *gorm.DB) error   // ID 为空时生成雪花 ID（已设则跳过）
```

- **ID 策略**：`Model` 基类主键固定 `uint64`，`app.id_strategy` 支持 `snowflake | auto`（auto=DB 自增、`BeforeCreate` 跳过生成）；`snowflake` 用 `bwmarrin/snowflake` 保证分布式唯一、时序递增。**uuid 主键用独立的 `UUIDModel` 基类**（`ID string` + `type:char(36)`，`BeforeCreate` 生成 UUID），不通过 `id_strategy` 切换。
- **软删除内建**：`gorm.DeletedAt` 类型使查询/删除自动过滤已删记录；`Unscoped()` 逃逸。
- 业务模型嵌入 `database.Model` 即获得主键/时间戳/软删/ID 生成，无需重复。

### 2.3 Repository 泛型（高频样板，非 gorm DSL 重写）

```go
// database/repository.go
type Repository[T any] struct { db *gorm.DB }
func NewRepository[T any](db *gorm.DB) *Repository[T]

func (r *Repository[T]) Create(ctx context.Context, v *T) error
func (r *Repository[T]) First(ctx context.Context, dest *T, conds ...any) error
func (r *Repository[T]) FirstByID(ctx context.Context, id any, dest *T) error
func (r *Repository[T]) Find(ctx context.Context, dest *[]T, conds ...any) error
func (r *Repository[T]) Count(ctx context.Context, conds ...any) (int64, error)
func (r *Repository[T]) Update(ctx context.Context, v *T) error
func (r *Repository[T]) Delete(ctx context.Context, v *T) error          // 软删除
func (r *Repository[T]) Restore(ctx context.Context, id any) error       // 恢复软删
func (r *Repository[T]) ForceDelete(ctx context.Context, id any) error   // 硬删除
func (r *Repository[T]) List(ctx context.Context, q Query) (*ListResult[T], error)
func (r *Repository[T]) Transaction(ctx context.Context, fn func(ctx context.Context) error) error
func (r *Repository[T]) DB() *gorm.DB   // 逃逸口：复杂查询回退裸 gorm

type Query struct {
    Page        int
    PageSize    int
    Where       map[string]any    // 等值过滤（AND）
    Like        map[string]string // 模糊过滤
    Order       string
    Preload     []string          // 预加载关联
    WithTrashed bool              // 含软删记录
}
type ListResult[T any] struct {
    Items       []T
    Total       int64
    Page        int
    PageSize    int
}
```

- **定位**：Repository 只收高频样板（CRUD/分页/软删/事务），**不做 gorm DSL 的重写**——join/group/子查询/复杂 where 用 `DB()` 逃逸回裸 gorm。避免把 gorm 再包一层不完整的查询语言。
- **分页与 HTTP 层联动**：`List` 的 `Page/PageSize` 与 [core-architecture.md](core-architecture.md) §5.1 的 `Context.Paginate` 对应。
- **事务**：`Transaction(ctx, fn)` 把事务绑到 `fn` 的 ctx，`fn` 内调用同一 Repository 的任意方法自动走事务（事务传播，Laravel-for-Go 模型）；跨表事务同理，方法内 `resolveDB(ctx, …)` 取事务连接；`From(ctx)`/`DB()` 逃逸回裸 gorm。
- **路由参数绑模型**（借鉴 Laravel Go `model.FromRoute`）：

```go
// database/bind.go（database 只 import gin + http，不 import router）
func FromRoute[T any](gc *gin.Context, repo *Repository[T], param string, dest *T) *http.Error
// 读 gc.Param(param)（如 "id"）→ repo.FirstByID → dest；找不到返回 http.ErrNotFound；成功返回 nil
```

  业务 handler 里 `if e := database.FromRoute(c.Context, repo, "id", &user); e != nil { c.Fail(e) }` 一行完成「取参 + 查库 + 404」。

## 3. redis

- **装配**：`redis` Provider 读 `[redis]`，建 go-redis 单例（`pool_size`），直接构造 `redis.New` 并 `app.SetRedis`。
- **用途**：作为 cache / queue / cron 锁 / session / ws-bus 的共享后端（各能力复用同一连接），不对外暴露裸 client，经各能力接口使用。

## 4. 迁移

- **首选版本化迁移**：`migrations/` 目录的 SQL 文件（`0001_xxx.up.sql`/`.down.sql`），版本记录在 `schema_migrations` 表；`migrate` 按序执行，`migrate:rollback` 回滚一步。`migrate --connection <name>` 指定目标连接（默认 `database.default`）。
- **AutoMigrate 仅开发环境**：`app.env != production` 时 `migrate` 可走 gorm `AutoMigrate` 快速建表；生产禁用——启动期校验 `app.env=production` 时拒绝 AutoMigrate，只允许版本化迁移。
- **回滚**：版本化迁移自带 down；AutoMigrate 不提供回滚（仅开发用）。

## 5. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-24 | gorm 二次封装 | 约定优先（减少 tag）+ `Model` 基类（雪花 ID/软删）+ 泛型 `Repository`（CRUD/分页/事务）+ `DB()` 逃逸口；不重写 tag、不重写 gorm DSL |
| Q-25 | 多数据源 | `default` + `connections.*` 命名连接 + `database.Manager`；读写分离用 gorm `dbresolver` 后置 |

## 6. 任务

- T3 gorm / redis / gocache Provider（连接池、单例、预热、命名策略）
- T30 多数据源 Manager（default + connections.*，懒实例化、Boot 校验、DB(name)/Database()）
- T29 gorm 二次封装：`Model` 基类（雪花 ID + 软删）+ 泛型 `Repository` + `Query/ListResult` + ID 策略可配；验收 `go test ./database -run 'TestModel|TestRepository|TestList|TestSoftDelete|TestTransaction|TestSnowflake'`
