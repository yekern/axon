//go:build !cgo

package database

import (
	"strings"
	"testing"

	"github.com/yekern/axon/config"
)

func TestSQLiteRequiresCGO(t *testing.T) {
	_, err := NewGorm(config.DatabaseConnection{Driver: "sqlite", Database: ":memory:"}, 0)
	if err == nil || !strings.Contains(err.Error(), "requires cgo") {
		t.Fatalf("NewGorm sqlite without cgo err = %v, want requires cgo", err)
	}
}
