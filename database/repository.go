package database

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

var (
	columnNameRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)
	preloadNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)
	orderTermRe   = regexp.MustCompile(`(?i)^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*(\s+(asc|desc))?(\s+nulls\s+(first|last))?$`)
	orderPartsRe  = regexp.MustCompile(`(?i)^([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*)(?:\s+(asc|desc))?(?:\s+nulls\s+(first|last))?$`)
)

// Repository is the generic CRUD base over a gorm connection. It wraps only
// high-frequency boilerplate (CRUD, pagination, soft delete, transactions);
// it is deliberately NOT a re-implementation of the gorm DSL — join/group/
// subquery/advanced where fall back to DB() (database.md §2.3).
type Repository[T any] struct {
	db *gorm.DB

	schemaOnce       sync.Once
	modelSchemaValue *schema.Schema
	schemaErr        error
}

// NewRepository wraps a gorm connection.
func NewRepository[T any](db *gorm.DB) *Repository[T] {
	return &Repository[T]{db: db}
}

// conn resolves the connection for a call: the transaction bound to ctx (when
// it belongs to the same connection) or r.db. Repository methods use it so a
// transaction propagates to nested calls automatically.
func (r *Repository[T]) conn(ctx context.Context) *gorm.DB {
	return resolveDB(ctx, r.db)
}

// Create inserts v (hooks run, ID/timestamps populated).
func (r *Repository[T]) Create(ctx context.Context, v *T) error {
	return r.conn(ctx).WithContext(ctx).Create(v).Error
}

// First loads the first matching record into dest. conds follow gorm
// semantics: (query, args…), a map, or a primary-key value.
func (r *Repository[T]) First(ctx context.Context, dest *T, conds ...any) error {
	return r.conn(ctx).WithContext(ctx).First(dest, conds...).Error
}

// FirstByID loads the record with the "id" primary key into dest. The id is
// always bound as a SQL parameter: GORM's First(dest, bareString) treats a
// non-numeric string as a raw SQL condition, which would allow route-parameter
// injection into the WHERE clause.
func (r *Repository[T]) FirstByID(ctx context.Context, id any, dest *T) error {
	return r.conn(ctx).WithContext(ctx).Where("id = ?", id).First(dest).Error
}

// Find loads all matching records into dest (dest is a *[]T).
func (r *Repository[T]) Find(ctx context.Context, dest *[]T, conds ...any) error {
	return r.conn(ctx).WithContext(ctx).Find(dest, conds...).Error
}

// Count returns the number of records matching conds.
func (r *Repository[T]) Count(ctx context.Context, conds ...any) (int64, error) {
	var n int64
	db := r.conn(ctx).WithContext(ctx).Model(new(T))
	if len(conds) > 0 {
		// gorm.Where has a required query arg; split the slice so the first
		// element is guaranteed present.
		db = db.Where(conds[0], conds[1:]...)
	}
	return n, db.Count(&n).Error
}

// Update writes all fields of v by primary key. It uses Updates (not Save)
// because Save has an upsert fallback that can resurrect a soft-deleted row:
// when the scoped UPDATE affects zero rows (deleted_at IS NOT NULL), Save
// falls back to INSERT … ON CONFLICT, clearing deleted_at and re-inserting
// missing rows. Updates updates active rows only.
func (r *Repository[T]) Update(ctx context.Context, v *T) error {
	// Model(v) so the WHERE is derived from v's primary key (not a zero-value
	// model); Select("*") writes all fields. Updates (unlike Save) has no upsert
	// fallback, so a soft-deleted row (0 rows matched) is never resurrected.
	return r.conn(ctx).WithContext(ctx).Model(v).Select("*").Updates(v).Error
}

// Delete soft-deletes v (sets DeletedAt). Use ForceDelete for a hard delete.
func (r *Repository[T]) Delete(ctx context.Context, v *T) error {
	return r.conn(ctx).WithContext(ctx).Delete(v).Error
}

// Restore clears the soft-delete marker on the record with primary key id.
func (r *Repository[T]) Restore(ctx context.Context, id any) error {
	return r.conn(ctx).WithContext(ctx).Unscoped().
		Model(new(T)).Where("id = ?", id).
		UpdateColumn("deleted_at", gorm.DeletedAt{}).Error
}

// ForceDelete hard-deletes the record with primary key id, bypassing soft delete.
// The id is bound as a SQL parameter (GORM's Delete(dest, bareString) treats a
// non-numeric string as a raw SQL condition, allowing deletion of unintended rows).
func (r *Repository[T]) ForceDelete(ctx context.Context, id any) error {
	return r.conn(ctx).WithContext(ctx).Unscoped().Where("id = ?", id).Delete(new(T)).Error
}

// Query filters a List call. Where is equal-filter (AND); Like is LIKE
// '%v%' (AND). WithTrashed includes soft-deleted records.
type Query struct {
	Page        int
	PageSize    int
	Where       map[string]any
	Like        map[string]string
	Order       string
	Preload     []string
	WithTrashed bool
}

// ListResult is a page of records plus the total count.
type ListResult[T any] struct {
	Items    []T
	Total    int64
	Page     int
	PageSize int
}

// List applies q's filters and returns a page. Page defaults to 1, PageSize to
// 20 (aligned with core-architecture §5.1). Items is a non-nil empty slice.
//
// Where/Like keys, Preload associations, and Order terms are validated as
// identifiers before being placed in SQL/association names, so request-derived
// filters or sort parameters cannot inject raw SQL. Advanced expressions
// should use Repository.DB() directly.
func (r *Repository[T]) List(ctx context.Context, q Query) (*ListResult[T], error) {
	if err := validateListQuery(q); err != nil {
		return nil, err
	}
	page, size := q.Page, q.PageSize
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = DefaultPageSize
	}
	if size > MaxPageSize {
		size = MaxPageSize
	}

	db := r.conn(ctx).WithContext(ctx).Model(new(T))
	if q.WithTrashed {
		db = db.Unscoped()
	}
	db = applyWhereLike(db, q.Where, q.Like)
	if q.Order != "" {
		for _, raw := range strings.Split(q.Order, ",") {
			term := strings.TrimSpace(raw)
			m := orderPartsRe.FindStringSubmatch(term)
			if len(m) == 0 {
				continue // already validated by validateListQuery above
			}
			expr := quoteRepoColumn(db, m[1])
			if m[2] != "" {
				expr += " " + strings.ToUpper(m[2])
			}
			if m[3] != "" {
				expr += " NULLS " + strings.ToUpper(m[3])
			}
			db = db.Order(expr)
		}
	}
	for _, p := range q.Preload {
		db = db.Preload(p)
	}

	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, err
	}

	items := make([]T, 0, size)
	if err := db.Offset((page - 1) * size).Limit(size).Find(&items).Error; err != nil {
		return nil, err
	}
	return &ListResult[T]{Items: items, Total: total, Page: page, PageSize: size}, nil
}

func validateListQuery(q Query) error {
	if err := validateWhereLike(q.Where, q.Like); err != nil {
		return err
	}
	if q.Order != "" {
		for _, raw := range strings.Split(q.Order, ",") {
			term := strings.TrimSpace(raw)
			if term == "" || !orderTermRe.MatchString(term) {
				return fmt.Errorf("database: invalid order term %q", raw)
			}
		}
	}
	return validatePreloads(q.Preload)
}

func validateWhereLike(where map[string]any, like map[string]string) error {
	for col := range where {
		if !columnNameRe.MatchString(col) {
			return fmt.Errorf("database: invalid where column %q", col)
		}
	}
	for col := range like {
		if !columnNameRe.MatchString(col) {
			return fmt.Errorf("database: invalid like column %q", col)
		}
	}
	return nil
}

func validatePreloads(preloads []string) error {
	for _, p := range preloads {
		if !preloadNameRe.MatchString(p) {
			return fmt.Errorf("database: invalid preload %q", p)
		}
	}
	return nil
}

func applyWhereLike(db *gorm.DB, where map[string]any, like map[string]string) *gorm.DB {
	for col, v := range where {
		db = db.Where(quoteRepoColumn(db, col)+" = ?", v)
	}
	for col, v := range like {
		db = db.Where(quoteRepoColumn(db, col)+" LIKE ?", "%"+v+"%")
	}
	return db
}

// quoteRepoColumn quotes each validated table/column identifier for the active
// dialect so reserved words (e.g. "group") work on MySQL/PostgreSQL/SQLite.
func quoteRepoColumn(db *gorm.DB, col string) string {
	dialect := ""
	if db != nil && db.Dialector != nil {
		dialect = db.Dialector.Name()
	}
	parts := strings.Split(col, ".")
	for i, p := range parts {
		parts[i] = quoteIdent(dialect, p)
	}
	return strings.Join(parts, ".")
}

// Transaction runs fn inside a transaction. fn's ctx carries the transaction,
// so Repository methods called inside fn resolve to it automatically — no
// need to pass a tx-bound Repository. Returning an error rolls back; nil
// commits.
func (r *Repository[T]) Transaction(ctx context.Context, fn func(ctx context.Context) error) error {
	// conn(ctx) so a transaction already on ctx is reused as a savepoint
	// (gorm's Transaction checks the ConnPool) rather than opening a second,
	// independent transaction on another pooled connection.
	return r.conn(ctx).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(withTx(ctx, tx))
	})
}

// DB returns the underlying gorm connection (escape hatch for joins, groups,
// subqueries and other queries Repository does not wrap).
func (r *Repository[T]) DB() *gorm.DB {
	return r.db
}
