package database

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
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
	snowNodeID atomic.Int64 // 0..1023; default 1 (single-node default)
	snowMu     sync.Mutex
	snowNode   *snowflake.Node
	snowNodeOf int64
	// lastSnowByNode keeps the last generated ID per node so switching
	// A -> B -> A cannot reset the sequence/high-water mark and emit duplicate
	// IDs when the same millisecond/node is reused.
	lastSnowByNode = make(map[int64]uint64)
)

func init() { snowNodeID.Store(1) }

// SetIDStrategy configures Model primary-key generation: "snowflake" (default)
// or "auto" (DB auto-increment). Any other value falls back to snowflake.
func SetIDStrategy(s string) { idStrategy.Store(s) }

// IDStrategy returns the currently effective primary-key strategy.
func IDStrategy() string { return currentStrategy() }

// SnowflakeNodeID returns the configured snowflake node ID.
func SnowflakeNodeID() int64 { return snowNodeID.Load() }

// SetNodeID configures the snowflake node ID (0..1023) used by new
// snowflake IDs. Multi-instance deployments MUST give each instance a distinct
// node ID so IDs generated in the same millisecond cannot collide.
func SetNodeID(id int64) error {
	if id < 0 || id > 1023 {
		return fmt.Errorf("database: snowflake node id %d out of range (0..1023)", id)
	}
	snowNodeID.Store(id)
	return nil
}

func currentStrategy() string {
	if idStrategy.Load() == "auto" {
		return "auto"
	}
	return "snowflake"
}

// nextSnowflake returns a distributed-unique, roughly time-ordered ID.
func nextSnowflake() (uint64, error) {
	return nextSnowflakeFor(snowNodeID.Load())
}

func nextSnowflakeFor(id int64) (uint64, error) {
	snowMu.Lock()
	defer snowMu.Unlock()
	if snowNode == nil || snowNodeOf != id {
		node, err := snowflake.NewNode(id)
		if err != nil {
			panic(err)
		}
		snowNode = node
		snowNodeOf = id
	}
	// Guard against wall-clock rollback and node switch-back: snowflake's
	// generator has no rollback protection and a newly constructed node starts
	// its sequence at 0, so compare against this node's last high-water mark.
	// Only the 12-bit sequence field may advance; incrementing the whole ID
	// would eventually carry into the node bits and impersonate another node.
	const seqMask uint64 = 1<<12 - 1
	last := lastSnowByNode[id]
	next := uint64(snowNode.Generate().Int64())
	if next <= last {
		high := last &^ seqMask
		seq := last & seqMask
		if seq >= seqMask {
			return 0, errors.New("database: snowflake sequence exhausted during clock rollback")
		}
		next = high | (seq + 1)
	}
	lastSnowByNode[id] = next
	return next, nil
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
	if m.ID != 0 {
		return nil
	}
	scope := scopeForTx(tx)
	strategy := scope.IDStrategy
	if strategy == "" {
		strategy = currentStrategy()
	}
	if strategy == "auto" {
		return nil
	}
	id, err := nextSnowflakeFor(scope.SnowflakeNode)
	if err != nil {
		return err
	}
	m.ID = id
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
