package engine

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWalkers_OrdersBySinceThenInstanceID pins the report order the drain relies
// on: oldest registration first, with the instance id as a deterministic
// tie-break when registrations share a start instant. It also pins the empty
// answer, so a consumer never has to distinguish nil from no walkers.
func TestWalkers_OrdersBySinceThenInstanceID(t *testing.T) {
	e := NewEngine(nil, nil, nil, nil, nil, nil, nil, nil, nil, "")
	assert.Empty(t, e.Walkers())

	later := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	earlyB := uuid.MustParse("00000000-0000-0000-0000-000000000003")
	earlyA := uuid.MustParse("00000000-0000-0000-0000-000000000002")

	earlySince := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	lateSince := earlySince.Add(time.Second)

	regs := make(map[uuid.UUID]*walkerReg)
	for _, id := range []uuid.UUID{later, earlyB, earlyA} {
		runCtx := registerLocked(e, id)
		reg, _ := runCtx.Value(walkerRegKey{}).(*walkerReg)
		require.NotNil(t, reg)
		regs[id] = reg
	}

	e.walkersMu.Lock()
	regs[later].since = lateSince
	regs[later].nodeID, regs[later].nodeType = "node-late", "script"
	regs[earlyB].since = earlySince
	regs[earlyB].nodeID, regs[earlyB].nodeType = "node-b", "llm_call"
	regs[earlyA].since = earlySince
	regs[earlyA].nodeID, regs[earlyA].nodeType = "node-a", "script"
	e.walkersMu.Unlock()

	got := e.Walkers()
	require.Len(t, got, 3)
	assert.Equal(t, []uuid.UUID{earlyA, earlyB, later}, []uuid.UUID{got[0].InstanceID, got[1].InstanceID, got[2].InstanceID},
		"registrations sort by Since, then by InstanceID")
	assert.Equal(t, WalkerInfo{InstanceID: earlyA, NodeID: "node-a", NodeType: "script", Since: earlySince}, got[0])
	assert.Equal(t, WalkerInfo{InstanceID: earlyB, NodeID: "node-b", NodeType: "llm_call", Since: earlySince}, got[1])
	assert.Equal(t, WalkerInfo{InstanceID: later, NodeID: "node-late", NodeType: "script", Since: lateSince}, got[2])
}
