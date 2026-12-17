package database

import (
	"testing"

	"github.com/bwmarrin/snowflake"
)

func TestSnowflakeRollbackIncrementsSequenceOnly(t *testing.T) {
	snowMu.Lock()
	oldNode, oldOf, oldLast := snowNode, snowNodeOf, lastSnowID
	snowMu.Unlock()
	oldID := snowNodeID.Load()
	t.Cleanup(func() {
		snowNodeID.Store(oldID)
		snowMu.Lock()
		snowNode, snowNodeOf, lastSnowID = oldNode, oldOf, oldLast
		snowMu.Unlock()
	})

	const seqMask uint64 = 1<<12 - 1
	const node uint64 = 7
	high := (uint64(1<<41)-1)<<22 | node<<12

	snowNodeID.Store(int64(node))
	nodeObj, err := snowflake.NewNode(int64(node))
	if err != nil {
		t.Fatal(err)
	}
	snowMu.Lock()
	snowNode = nodeObj
	snowNodeOf = int64(node)
	lastSnowID = high | 4000
	snowMu.Unlock()

	id, err := nextSnowflake()
	if err != nil {
		t.Fatalf("nextSnowflake: %v", err)
	}
	if id&^seqMask != high || id&seqMask != 4001 {
		t.Fatalf("rollback id = %#x, want high=%#x seq=4001", id, high)
	}

	// Exhausting the 12-bit sequence must error instead of carrying into the
	// node bits.
	snowMu.Lock()
	lastSnowID = high | seqMask
	snowMu.Unlock()
	if _, err := nextSnowflake(); err == nil {
		t.Fatal("sequence exhaustion during rollback should error")
	}
}
