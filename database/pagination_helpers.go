package database

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

const (
	// DefaultPageSize is used when a page/limit value is omitted.
	DefaultPageSize = 20
	// MaxPageSize bounds offset and cursor page sizes to protect memory/DB time.
	MaxPageSize = 100
)

var (
	columnNameRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)
	preloadNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)
)

// modelSchema parses and caches the GORM schema for T on this Repository.
func (r *Repository[T]) modelSchema() (*schema.Schema, error) {
	r.schemaOnce.Do(func() {
		if r.db == nil {
			r.schemaErr = errors.New("database: repository has nil db")
			return
		}
		namer := r.db.NamingStrategy
		if namer == nil {
			namer = schema.NamingStrategy{}
		}
		r.modelSchemaValue, r.schemaErr = schema.Parse(new(T), &sync.Map{}, namer)
		if r.schemaErr != nil {
			r.schemaErr = fmt.Errorf("database: parse model schema: %w", r.schemaErr)
		}
	})
	return r.modelSchemaValue, r.schemaErr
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

// cursorFilterSignature returns a stable digest of the cursor filters that
// define the matching row set. encoding/json sorts map keys and normalizes
// scalar/time/bytes values, so equivalent filters built in a different order
// share a signature. Preload and IncludeTotal intentionally do not participate
// because they do not change which rows belong to the keyset walk.
func cursorFilterSignature(where map[string]any, like map[string]string, withTrashed bool) (string, error) {
	type filter struct {
		Where       map[string]any    `json:"where,omitempty"`
		Like        map[string]string `json:"like,omitempty"`
		WithTrashed bool              `json:"with_trashed,omitempty"`
	}
	payload, err := json.Marshal(filter{Where: where, Like: like, WithTrashed: withTrashed})
	if err != nil {
		return "", fmt.Errorf("database: invalid cursor filter value: %w", err)
	}
	sum := sha256.Sum256(payload)
	return fmt.Sprintf("sha256:%x", sum), nil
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
