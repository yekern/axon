package cron

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/yekern/axon/cache"
)

// lockKeyPrefix namespaces cron job locks in the shared cache.
const lockKeyPrefix = "cron:lock:"

// jobLock is the per-run distributed lock: SET NX to acquire, and renew/release
// only when the stored owner still matches, so a lock that expired and was
// taken over is never renewed or deleted by the previous holder. T37 extracts
// this into the generic lock.Lock primitive.
type jobLock struct {
	store cache.AtomicLockStore
	key   string
	owner string
	ttl   time.Duration
}

// newJobLock builds a lock with a fresh random owner token.
func newJobLock(store cache.AtomicLockStore, key string, ttl time.Duration) (*jobLock, error) {
	owner, err := newOwnerToken()
	if err != nil {
		return nil, err
	}
	return &jobLock{store: store, key: key, owner: owner, ttl: ttl}, nil
}

func (l *jobLock) acquire(ctx context.Context) (bool, error) {
	return l.store.SetNX(ctx, l.key, l.owner, l.ttl)
}

func (l *jobLock) renew(ctx context.Context) (bool, error) {
	return l.store.CompareAndRenew(ctx, l.key, l.owner, l.ttl)
}

func (l *jobLock) release(ctx context.Context) (bool, error) {
	return l.store.CompareAndDelete(ctx, l.key, l.owner)
}

func newOwnerToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
