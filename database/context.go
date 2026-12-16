package database

import (
	"context"

	"gorm.io/gorm"
)

// Transaction propagation (Laravel-for-Go model): a transaction is bound to
// ctx, and Repository methods resolve their connection from ctx so nested
// calls inside a transaction run on it automatically — no explicit tx passing.

type txKey struct{}

// withTx appends a transaction to ctx's transaction stack. Transactions on
// different connections coexist; resolveDB picks the one matching a
// Repository's connection.
func withTx(ctx context.Context, tx *gorm.DB) context.Context {
	txs, _ := ctx.Value(txKey{}).([]*gorm.DB)
	stack := append(append([]*gorm.DB(nil), txs...), tx)
	return context.WithValue(ctx, txKey{}, stack)
}

// resolveDB returns the most recent transaction bound to ctx that belongs to
// the same underlying connection as fallback; otherwise fallback. This keeps
// a transaction from connection A from leaking into a Repository bound to
// connection B, and lets transactions on different connections coexist.
func resolveDB(ctx context.Context, fallback *gorm.DB) *gorm.DB {
	txs, _ := ctx.Value(txKey{}).([]*gorm.DB)
	for i := len(txs) - 1; i >= 0; i-- {
		if sameConn(txs[i], fallback) {
			return txs[i]
		}
	}
	return fallback
}

// sameConn reports whether two gorm handles share the same *sql.DB.
func sameConn(a, b *gorm.DB) bool {
	adb, err1 := a.DB()
	bdb, err2 := b.DB()
	return err1 == nil && err2 == nil && adb == bdb
}
