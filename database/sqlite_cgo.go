//go:build cgo

package database

import (
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newSQLiteDialector(dsn string) (gorm.Dialector, error) {
	return sqlite.Open(dsn), nil
}
