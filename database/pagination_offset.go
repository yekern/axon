package database

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

var (
	orderTermRe  = regexp.MustCompile(`(?i)^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*(\s+(asc|desc))?(\s+nulls\s+(first|last))?$`)
	orderPartsRe = regexp.MustCompile(`(?i)^([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*)(?:\s+(asc|desc))?(?:\s+nulls\s+(first|last))?$`)
)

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
