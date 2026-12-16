package database

import (
	"sync"
	"time"

	"github.com/bwmarrin/snowflake"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Primary-key generation strategy. The Model base class reads it from the
// package-level default, which bootstrap sets from app.id_strategy (T8). The
// default is snowflake; only the literal "auto" switches to DB auto-increment.
var (
	idStrategy atomicString
	snowNode   *snowflake.Node
	snowOnce   sync.Once
)

// SetIDStrategy configures Model primary-key generation: "snowflake" (default)
// or "auto" (DB auto-increment). Any other value falls back to snowflake.
func SetIDStrategy(s string) { idStrategy.Store(s) }

func currentStrategy() string {
	if idStrategy.Load() == "auto" {
		return "auto"
	}
	return "snowflake"
}

// nextSnowflake returns a distributed-unique, roughly time-ordered ID.
// Node ID is fixed at 1 (single-node default); multi-node deployment needs a
// per-instance node ID (out of first-version scope).
func nextSnowflake() uint64 {
	snowOnce.Do(func() {
		node, err := snowflake.NewNode(1)
		if err != nil {
			panic(err)
		}
		snowNode = node
	})
	return uint64(snowNode.Generate().Int64())
}

// Model is the base class for business models: uint64 primary key, created/
// updated timestamps, and soft delete. Embed it and you get ID generation,
// timestamps and soft-delete for free (database.md §2.2).
//
// ID is snowflake by default; with id_strategy=auto it falls back to DB
// auto-increment. For string UUID keys use UUIDModel.
type Model struct {
	ID        uint64         `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

// BeforeCreate generates a snowflake ID when empty. With the "auto" strategy
// it skips, letting the DB auto-increment. An explicit ID is never overridden.
func (m *Model) BeforeCreate(tx *gorm.DB) error {
	if m.ID == 0 && currentStrategy() == "snowflake" {
		m.ID = nextSnowflake()
	}
	return nil
}

// UUIDModel is the string-UUID base class: primary key is a char(36) UUIDv4.
// Use it when the ID must be a UUID; it is independent of app.id_strategy.
type UUIDModel struct {
	ID        string         `gorm:"primaryKey;type:char(36)" json:"id"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

// BeforeCreate generates a UUIDv4 when empty; an explicit ID is kept.
func (u *UUIDModel) BeforeCreate(tx *gorm.DB) error {
	if u.ID == "" {
		u.ID = uuid.NewString()
	}
	return nil
}
