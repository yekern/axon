package database

import "sync/atomic"

// env is the current app.env, set once by bootstrap. AutoMigrate is refused in
// production so schema changes only come from versioned migrations.
var appEnv atomic.Value

// SetEnv records the run mode (bootstrap sets it from app.env).
func SetEnv(env string) { appEnv.Store(env) }

// CurrentEnv returns the recorded run mode ("" before SetEnv).
func CurrentEnv() string {
	v, _ := appEnv.Load().(string)
	return v
}
