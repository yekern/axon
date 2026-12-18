//go:build !cgo

package database

import (
	"fmt"

	"gorm.io/gorm"
)

func newSQLiteDialector(string) (gorm.Dialector, error) {
	return nil, fmt.Errorf("database: sqlite driver requires cgo; rebuild with CGO_ENABLED=1 and a C compiler, or use mysql/postgres")
}
