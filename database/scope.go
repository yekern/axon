package database

import (
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/yekern/axon/crypt"
)

// Scope carries the Application-level values that the Model base class and
// GORM timestamps need. Applying it to a *gorm.DB keeps those values isolated
// per Application instead of depending solely on package globals.
type Scope struct {
	Env           string
	IDStrategy    string
	SnowflakeNode int64
	Location      *time.Location
	Cipher        *crypt.Cipher
}

const scopeInstanceKey = "axon:database:scope"

// dbScopeRegistry keeps the latest Application Scope attached to a *gorm.DB
// root so operations outside GORM hooks (notably database.AutoMigrate) can read
// the scoped environment instead of falling back to the process global.
var dbScopeRegistry sync.Map // map[*gorm.DB]Scope

// ScopeRegistrySize returns the number of live *gorm.DB scope registrations.
func ScopeRegistrySize() int {
	count := 0
	dbScopeRegistry.Range(func(_, _ any) bool {
		count++
		return true
	})
	return count
}

// UnregisterScope removes the Application Scope attached to db. It is
// idempotent and is called by Manager.Close so closed GORM handles are not
// retained by the process-global compatibility registry.
func UnregisterScope(db *gorm.DB) {
	if db == nil {
		return
	}
	dbScopeRegistry.Delete(db)
}

// ApplyScope attaches scope to db: GORM NowFunc uses the scope location and
// every Create sees the scope before Model.BeforeCreate runs. A later
// SetScope/ApplyScope on the same DB replaces the callback registration.
func ApplyScope(db *gorm.DB, scope Scope) {
	if db == nil {
		return
	}
	dbScopeRegistry.Store(db, scope)
	if scope.Location != nil {
		loc := scope.Location
		db.Config.NowFunc = func() time.Time { return time.Now().In(loc) }
	}
	apply := func(tx *gorm.DB) {
		if tx == nil || tx.Statement == nil {
			return
		}
		tx.Statement.Settings.Store(scopeInstanceKey, scope)
		if scope.Cipher != nil {
			tx.Statement.Context = crypt.WithCipher(tx.Statement.Context, scope.Cipher)
		}
	}
	db.Callback().Create().Before("gorm:before_create").Register("axon:apply_scope", apply)
	db.Callback().Update().Before("gorm:before_update").Register("axon:apply_scope", apply)
	db.Callback().Query().Before("gorm:query").Register("axon:apply_scope", apply)
	db.Callback().Delete().Before("gorm:before_delete").Register("axon:apply_scope", apply)
}

// ScopeForDB returns the Application Scope bound to db (via ApplyScope or a
// database.Manager), or false for an unscoped/legacy connection.
func ScopeForDB(db *gorm.DB) (Scope, bool) {
	if db == nil {
		return Scope{}, false
	}
	if v, ok := dbScopeRegistry.Load(db); ok {
		if scope, ok := v.(Scope); ok {
			return scope, true
		}
	}
	if db.Statement != nil {
		if v, ok := db.Statement.Settings.Load(scopeInstanceKey); ok {
			if scope, ok := v.(Scope); ok {
				return scope, true
			}
		}
	}
	return Scope{}, false
}

func scopeForTx(tx *gorm.DB) Scope {
	if tx != nil && tx.Statement != nil {
		if v, ok := tx.Statement.Settings.Load(scopeInstanceKey); ok {
			if scope, ok := v.(Scope); ok {
				return scope
			}
		}
	}
	if scope, ok := ScopeForDB(tx); ok {
		return scope
	}
	return Scope{
		Env:           CurrentEnv(),
		IDStrategy:    IDStrategy(),
		SnowflakeNode: SnowflakeNodeID(),
		Location:      time.Local,
	}
}
