# 完善分页功能:offset 分页加固 + 游标(keyset)分页快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联代码:`database/pagination.go`、`database/repository.go`、`http/response.go`、`router/context_response.go`、`scaffold/templates/examples/database.go.tmpl`
> 契约:[database.md](../../architecture/database.md)、[manual/database.md](../../manual/database.md)、[core-architecture.md](../../architecture/core-architecture.md) §5.1、[manual/http.md](../../manual/http.md)
> 取代:无|被取代:无

## 1. 现有 offset 分页加固

- `database.DefaultPageSize = 20`、`database.MaxPageSize = 100` 导出常量;`Repository.List` 与 `ListCursor` 统一默认 20、上限 100(超限截断),避免绕过 `Context.Paginate` 直接传大页大小导致大查询/内存压力。
- `List` 仍先 `Count` 再 `Offset/Limit`,返回 `ListResult{Items, Total, Page, PageSize}`,保持既有 API 兼容;`Items` 非 nil,预分配结果容量。
- 复杂 GORM 查询仍可通过 `repo.DB().Offset(...).Limit(...).Find(...)` 自行分页。

## 2. 新增 cursor/keyset 分页

### 2.1 Repository API

```go
type CursorQuery struct {
    Limit        int               // 默认 20,上限 100
    Cursor       string            // 上一页 NextCursor;首页空
    Order        string            // 列 + ASC/DESC;省略时按主键 DESC
    Where        map[string]any    // 等值过滤
    Like         map[string]string // 模糊过滤
    Preload      []string
    WithTrashed  bool
    IncludeTotal bool              // 默认 false,不执行 COUNT
}

type CursorResult[T any] struct {
    Items      []T
    Limit      int
    HasMore    bool
    NextCursor string
    Total      *int64 // 仅 IncludeTotal=true 时非 nil
}

func (r *Repository[T]) ListCursor(ctx context.Context, q CursorQuery) (*CursorResult[T], error)
```

实现要点:

- **稳定排序**:校验 `Order` 为合法 `列 [ASC|DESC]`(拒绝 `NULLS FIRST/LAST`、未知列、重复列、原始 SQL 片段);通过 GORM schema 查找字段;缺少主键列时自动追加主键 tie-breaker,方向跟随最后一个排序项(例如 `created_at DESC` → `created_at DESC, id DESC`)。
- **keyset 条件**:
  - 同向排序使用 SQL 行值比较 `(c1, c2) < (?, ?)` / `(c1, c2) > (?, ?)`,便于利用复合索引范围扫描;
  - 混合 `ASC/DESC` 使用等价的 `OR-of-AND` 展开:`(a > ?) OR (a = ? AND b < ?)`。
- **不透明游标**:base64url JSON,含版本、排序列签名、按类型编码的列值;支持 int/uint/float/string/bool/time/[]byte,显式拒绝 NULL/typed-nil []byte、NaN/Inf、不支持的复杂类型;校验 token 长度(≤4KiB)、版本、JSON 完整性、排序签名与值数量;顺序/分页条件变化返回明确错误。时间值保留扫描到的时区偏移(不归一化到 UTC),修复 SQLite 非 UTC 主机上文本时间比较导致跨页漏行的问题。
- **性能**:一次查询 `Limit+1` 条计算 `HasMore`,默认不执行 `COUNT`;`IncludeTotal=true` 时才额外 `COUNT` 完整过滤集合(在 keyset 条件之前统计);仅当需要生成 `NextCursor` 时额外执行一次 `IS NULL` 存在性检查(防止 NULL 排在后续页被静默跳过),最后一页无此查询;schema 在 Repository 上用 `sync.Once` 缓存。
- **标识符安全**:ORDER BY 使用 GORM `clause.OrderByColumn`,keyset 条件通过当前 Dialector 的 `QuoteTo` 引用列名,支持 `group` 等 SQL 关键字列与合法 `table.column` 形式。
- **功能一致**:`Where`/`Like`/`Preload`/`WithTrashed` 与 `List` 一致;软删除默认过滤;空结果 `Items` 始终非 nil;最后一页 `HasMore=false, NextCursor=""`。
- **精度/边界**:时间值按 RFC3339Nano 编码并保留原时区偏移与纳秒;大整数按字符串编码避免 JSON float 精度丢失;取消的/非法游标不会执行 DB 查询。
- **边界约定**:排序字段应为非 NULL 且在翻页期间稳定;过滤条件/排序必须与首页一致;NULL 排序值在需要生成下一页游标时返回明确错误,可改用 offset 分页或非空排序列。keyset 适合信息流/大表,offset 继续用于管理后台/需要精确总数的场景。

## 3. HTTP 分页信封

- `http.Response` 新增可选 `Cursor *http.CursorPagination json:"cursor,omitempty"`(与 `pagination` 互斥使用)。
- `http.CursorPagination`:`limit`、`next_cursor?`、`has_more`、`total?(仅调用方传值时)`。
- `router.Context` 新增:
  - `SuccessCursor(data, cursor)` → `{code:0, message:"success", data:..., cursor:{...}, request_id}`;
  - `CursorPaginate(limit, nextCursor, hasMore, total...)`:limit 默认 20/上限 100;`hasMore=false` 时自动清空 `next_cursor`;可选 `total` 转成 `*int64`。
- 现有 `Success(data, c.Paginate(...))` offset 分页保持不变。

## 4. 模板与文档

- 生成项目 `examples/database.go` 增加 `ListPostsCursorDemo` 示例。
- 更新 `docs/manual/database.md`、`docs/architecture/database.md`、`docs/architecture/core-architecture.md` §5.1、`docs/manual/http.md`、`docs/manual/README.md`、`docs/architecture/framework-overview.md`、`docs/architecture/testing.md`。
- 新增回归测试 `database/pagination_test.go`、`router/context_response_test.go` 的 cursor 用例。

## 5. 验证

- `go test ./database ./http ./router ./scaffold -count=1` 通过
- `go test -race ./database ./http ./router ./scaffold -count=1` 通过
- `go build ./...`、`go vet ./...`、`go test ./...` 通过(36 个包)
- `go test -race ./...` 通过(36 个包)
- 生成项目 `axon new example.com/pagercheck` + 本地 replace + `go mod tidy && go build ./...` 通过
- 文档链接检查通过
- 代码审查回归:SQL 关键字排序列(`group`)、SQLite 非 UTC 时间游标、边界之后存在 NULL 排序列、util 大数取整/长日期差/Chunk 最大 size、util 文档示例可编译均补充测试并修复

## 6. 代码审查修正

- NULL 排序列不再只检查边界行:存在下一页时对过滤结果做一次 `IS NULL` 存在性检查,避免 NULL 行被 keyset 比较静默跳过;typed-nil `[]byte` 按 NULL 拒绝。
- 时间游标保留扫描到的时区偏移,修复 SQLite 在非 UTC 主机上的跨页漏行。
- ORDER BY 与 keyset 谓词改用 Dialector 引用标识符,修复 `group` 等 SQL 关键字列名导致的语法错误。
- 同步修正 `docs/README.md` 手册计数与 `docs/architecture/framework-overview.md` 默认转换函数列表。
