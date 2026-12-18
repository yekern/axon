# 数据访问（database + redis + 迁移）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`database/{manager.go,migrate.go,repository.go,pagination_*.go,identifier.go}`、`database/internal/migrate/*`、`support/`
> 契约：[framework-overview.md](framework-overview.md) §6（`DatabaseConfig`/`RedisConfig`）
> 取代：无｜被取代：无

## 1. gorm 装配与多数据源

- **DSN 由框架按 driver 生成**：每个连接只配 `host/port/database/username/password`（sqlite 只填 `database`=文件路径），**不手写 DSN**；`params` 提供驱动专属参数覆盖（mysql 默认 `charset=utf8mb4&parseTime=True&loc=Local`，postgres 默认 `sslmode=disable`）。`parseTime=True` + `loc=Local` 尊重 [framework-overview.md](framework-overview.md) §6 的 `app.timezone`。
- **SQLite 驱动按 CGO 可选编译**：`database/sqlite_cgo.go`（`//go:build cgo`）导入 `gorm.io/driver/sqlite`（`mattn/go-sqlite3`），`database/sqlite_nocgo.go`（`//go:build !cgo`）返回明确错误；因此 `CGO_ENABLED=0` 构建不含 SQLite/CGO 且可交叉编译，MySQL/PostgreSQL 驱动保持纯 Go。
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

- **ID 策略**：`Model` 基类主键固定 `uint64`，`app.id_strategy` 支持 `snowflake | auto`（auto=DB 自增、`BeforeCreate` 跳过生成）；`snowflake` 用 `bwmarrin/snowflake` 保证分布式唯一、时序递增，节点号由 `app.snowflake_node`（0..1023，默认 1）配置——**多实例部署必须为每个实例配置不同节点号**，否则同一毫秒内会生成重复 ID。**uuid 主键用独立的 `UUIDModel` 基类**（`ID string` + `type:char(36)`，`BeforeCreate` 生成 UUID），不通过 `id_strategy` 切换。
- **生产 AutoMigrate 保护(T88)**：`database.AutoMigrate` 优先读取连接的 Application `Scope.Env`（`ApplyScope`/`Manager.SetScope` 绑定），无 scope 时回退进程级 `database.CurrentEnv` 兼容 shim；production 下直接返回错误，只允许版本化迁移。不同 Application 的本地/生产 scope 可并存互不覆盖。
- **Scope cipher 绑定(T89)**：`database.Scope` 增加 `Cipher *crypt.Cipher`;`ApplyScope` 在 Create/Update/Query/Delete 回调中保存 scope 并把 cipher 注入 GORM statement context,供 `crypt.Encrypted.GormValue` 使用;bootstrap 将 `app.Cipher()` 传给 `Manager.SetScope`。未绑定 scope/手动构造的 DB 仍回退全局 `crypt.Default`。
- **Scope registry 生命周期(T98)**：`Manager.Close()` 在关闭连接时同步 `UnregisterScope(db)`，注册表不再永久持有已关闭的 `*gorm.DB`；全局兼容调用 `ApplyScope` 的调用方需在连接关闭时显式 `UnregisterScope`。`ScopeRegistrySize()` 提供可观测计数；注销后 `ScopeForDB` 返回 false，`AutoMigrate` 回退进程全局 `CurrentEnv` 判定，重复 `ApplyScope` 覆盖同一条目且 `UnregisterScope` 幂等。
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
func (r *Repository[T]) List(ctx context.Context, q Query) (*ListResult[T], error) // offset 分页；PageSize 默认 20 上限 100
func (r *Repository[T]) ListCursor(ctx context.Context, q CursorQuery) (*CursorResult[T], error) // keyset/游标分页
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

type CursorQuery struct {
    Limit        int               // 默认 20，上限 100
    Cursor       string            // 不透明游标（上一页 NextCursor；首页空）
    Order        string            // 列 + ASC/DESC；缺主键时自动追加主键 tie-breaker
    Where        map[string]any    // 与 List 相同的等值过滤
    Like         map[string]string // 模糊过滤
    Preload      []string          // 预加载关联
    WithTrashed  bool              // 含软删记录
    IncludeTotal bool              // 默认 false，避免 COUNT；true 时填 Total
}
type CursorResult[T any] struct {
    Items      []T
    Limit      int
    HasMore    bool
    NextCursor string
    Total      *int64 // 仅 IncludeTotal=true 时非 nil
}
```

- **定位**：Repository 只收高频样板（CRUD/分页/软删/事务），**不做 gorm DSL 的重写**——join/group/子查询/复杂 where 用 `DB()` 逃逸回裸 gorm。避免把 gorm 再包一层不完整的查询语言。
- **分页与 HTTP 层联动**：`List` 的 offset 分页与 `Context.Paginate` 对应；`ListCursor` 的 keyset 分页与 `Context.CursorPaginate`/`Context.SuccessCursor` 对应。
- **游标分页实现**：按 `Order` + 自动补齐的主键 tie-breaker 构造 keyset 条件；同一方向用 SQL 行值比较 `(col1,col2) < (?,?)`（可走索引范围扫描），混合 `ASC/DESC` 用 `(a > ?) OR (a = ? AND b < ?)` 展开；游标为 base64url JSON（v2：版本+排序列签名+过滤条件签名+按类型编码的列值，长度上限 4KiB），校验 `Order` 不匹配、过滤签名不匹配、损坏、非法列或旧版本 token 即返回错误；过滤签名是 `Where`/`Like`/`WithTrashed` 的规范化 SHA-256 摘要（map 键排序、标量值归一），`Preload`/`IncludeTotal`/`Limit` 不参与签名，不影响行集；一次取 `Limit+1` 计算 `HasMore`，默认不执行 `COUNT`；排序列出现 NULL 时拒绝生成游标（避免跨数据库 NULL 排序歧义，提示改用非空排序列或 offset 分页）；排序字段值须在翻页期间保持稳定。v1 游标无过滤签名，升级后直接拒绝（`unsupported cursor version`），客户端需从首页重新分页。
- **事务**：`Transaction(ctx, fn)` 把事务绑到 `fn` 的 ctx，`fn` 内调用同一 Repository 的任意方法自动走事务（事务传播，Laravel-for-Go 模型）；跨表事务同理，方法内 `resolveDB(ctx, …)` 取事务连接；`From(ctx)`/`DB()` 逃逸回裸 gorm。
- **路由参数绑定与数据层解耦(T87)**：数据层只保留纯查询 API 和 neutral 参数接口,不再直接依赖 gin / `axon/http`：

```go
// database/bind.go（仅 context/gorm/support/apierror）
type RouteContext interface {
    context.Context
    Param(key string) string // *gin.Context 满足
}
func BindByID[T any](ctx context.Context, repo *Repository[T], id string, dest *T) error // 找不到返回 gorm.ErrRecordNotFound
func FromRoute[T any](gc RouteContext, repo *Repository[T], param string, dest *T) *apierror.Error // Deprecated 兼容包装
```

  推荐在 router/HTTP 适配层绑定:`router.BindByID(c, repo, "id", &user)`(`*axonhttp.Error`:缺参/记录 404、其它错误 ErrInternal 副本并携带 cause);旧 `database.FromRoute(c.Context, repo, "id", &user)` 仍兼容并保留相同 404/内部错误语义,但已弃用。`database` 包自身不 import gin、`net/http` 或 `axon/http`;`axon/http.Error` 与 neutral `support/apierror.Error` 为类型别名,保持返回类型兼容。

## 3. redis

- **装配**：`redis` Provider 读 `[redis]`，建 go-redis 单例（`pool_size`），直接构造 `redis.New` 并 `app.SetRedis`。
- **用途**：作为 cache / queue / cron 锁 / session / ws-bus 的共享后端（各能力复用同一连接），不对外暴露裸 client，经各能力接口使用。

## 4. 迁移

- **SQL 迁移（goose）**：`database/migrations/` 目录使用 [pressly/goose](https://github.com/pressly/goose) v3  Provider，**单文件同时包含 Up/Down**：文件命名 `<数字版本>_<name>.sql`，内容用 `-- +goose Up` / `-- +goose Down` 标注；版本记录在 `goose_db_version`。支持 goose 的 Go 迁移（`goose.AddMigration` 注册到全局 registry 后自动合并）与 `-- +goose StatementBegin/End`。`Migrator` 开启 `WithAllowOutofOrder(true)`。`go run . migrate --connection <name>` 指定目标连接（默认 `database.default`）。
- **命令**（在生成项目根目录）: `go run . migrate`（应用 pending）、`go run . migrate:status`（列出 migration / ran|pending / applied_at）、`go run . migrate:fresh`（drop 所有 table/view 后从零重跑）、`go run . migrate:rollback`（执行最新一条迁移的 goose Down）。生产环境 `migrate` / `migrate:fresh` / `migrate:rollback` 必须显式 `--force`，否则拒绝执行。
- **事务与 NO TRANSACTION**：goose 默认每条 SQL 迁移在事务中执行；文件顶部加 `-- +goose NO TRANSACTION` 可关闭事务（用于 `CREATE INDEX CONCURRENTLY` 等不可事务语句）。goose 内部负责 SQL 解析（`-- +goose Up/Down`、StatementBegin/End），axon 不再自维护 SQL 拆分器与 `.up.sql/.down.sql` 双文件。
- **并发安全**：Postgres/MySQL 交由 goose Provider 的锁机制：Postgres 使用 `lock.NewPostgresSessionLocker`（session advisory lock），MySQL 使用 `lock.NewMySQLTableLocker`（表 lease + heartbeat，要求连接池 `max_open_conns != 1`）。**SQLite 未启用 goose 跨进程锁**：并发运行多个 migrate 进程操作同一 SQLite 文件不受支持，需外部串行化（或改用 Postgres/MySQL）；单进程迁移依赖 goose 的事务与 SQLite 文件锁。
- **框架表**：database queue/cache 驱动的队列/缓存表由 `go run . migrate` 在文件迁移后按配置表名幂等建立（开发环境驱动打开时自动建表；生产不自动建表，未迁移时写入报错提示运行 `go run . migrate`）。
- **AutoMigrate 仅开发环境**：`app.env != production` 时可用 gorm `AutoMigrate` 快速建表；生产禁用——启动期校验拒绝 AutoMigrate，只允许迁移。
- **与 laravel-go-framework / goose 的关系**：参考 laravel-go 的迁移命令面（status/fresh/生产 `--force`/迁移锁）；具体迁移执行引擎采用成熟第三方库 goose（单文件 Up/Down、支持 Go 迁移），不再自研 SQL 拆分与 schema builder；表结构继续通过 SQL 或 goose Go migration 中的 GORM/原生 SQL 表达，保持 axon「GORM 二次封装、不重写 DSL」的定位。
- **T114 包边界**：goose provider/dialect/session locker、迁移状态/回滚/fresh/drop helper 迁入 `database/internal/migrate`（`provider.go`、`runner.go`、`fresh.go`）；公开 `database.Migrator`/`MigrationStatus` 通过类型别名保持字段/方法与错误兼容，`AutoMigrate` 与 Scope 生产拒绝仍在 public facade。原 `pagination.go`/`repository.go` 分页逻辑拆为 `pagination_helpers.go`（共享常量/过滤/schema）、`pagination_cursor.go`（keyset/token/order）、`pagination_offset.go`（Query/List/ListResult），Repository 保留 CRUD/事务/DB 逃逸口；内部 migrate 不反向 import public database。

## 5. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-24 | gorm 二次封装 | 约定优先（减少 tag）+ `Model` 基类（雪花 ID/软删）+ 泛型 `Repository`（CRUD/分页/事务）+ `DB()` 逃逸口；不重写 tag、不重写 gorm DSL |
| Q-25 | 多数据源 | `default` + `connections.*` 命名连接 + `database.Manager`；读写分离用 gorm `dbresolver` 后置 |

## 6. 任务

- T3 gorm / redis / cache Provider（连接池、单例、预热、命名策略）
- T30 多数据源 Manager（default + connections.*，懒实例化、Boot 校验、DB(name)/Database()）
- T29 gorm 二次封装：`Model` 基类（雪花 ID + 软删）+ 泛型 `Repository` + `Query/ListResult` + ID 策略可配；验收 `go test ./database -run 'TestModel|TestRepository|TestList|TestSoftDelete|TestTransaction|TestSnowflake'`
- T87 数据绑定与 router 解耦：neutral `RouteContext`/纯 `database.BindByID`、`router.BindByID` 适配层、`database.FromRoute` 弃用兼容、database 无 gin/http 依赖回归。
- T88 Application 时区与数据库作用域闭环：`ScopeForDB`/AutoMigrate scope env、cron location 注入、util `LocationOrDefault` 显式时区路径。
- T89 `crypt.Encrypted` 与 DB/App cipher 作用域绑定：Scope.Cipher、GORM context 注入、v3 key-id 注册表读取与无 scope 兼容。
- T114 `database` 迁移内部化与分页文件拆分：`internal/migrate`（provider/runner/fresh）、公开 Migrator 别名委托；分页拆为 helpers/cursor/offset，保留 SQL 与泛型行为。
