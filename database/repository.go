package database

import (
	"context"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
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
