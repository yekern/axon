package database

import (
	"time"

	"gorm.io/gorm"
)

// Scope carries the Application-level values that the Model base class and
// GORM timestamps need. Applying it to a *gorm.DB keeps those values isolated
// per Application instead of depending solely on package globals.
type Scope struct {
	Env           string
	IDStrategy    string
	SnowflakeNode int64
	Location      *time.Location
}

const scopeInstanceKey = "axon:database:scope"

// ApplyScope attaches scope to db: GORM NowFunc uses the scope location and
// every Create sees the scope before Model.BeforeCreate runs. A later
// SetScope/ApplyScope on the same DB replaces the callback registration.
func ApplyScope(db *gorm.DB, scope Scope) {
	if db == nil {
		return
	}
	if scope.Location != nil {
		loc := scope.Location
		db.Config.NowFunc = func() time.Time { return time.Now().In(loc) }
	}
	db.Callback().Create().Before("gorm:before_create").Register("axon:apply_scope", func(tx *gorm.DB) {
		if tx != nil && tx.Statement != nil {
			tx.Statement.Settings.Store(scopeInstanceKey, scope)
		}
	})
}

func scopeForTx(tx *gorm.DB) Scope {
	if tx != nil && tx.Statement != nil {
		if v, ok := tx.Statement.Settings.Load(scopeInstanceKey); ok {
			if scope, ok := v.(Scope); ok {
				return scope
			}
		}
	}
	return Scope{
		Env:           CurrentEnv(),
		IDStrategy:    IDStrategy(),
		SnowflakeNode: SnowflakeNodeID(),
		Location:      time.Local,
	}
}
