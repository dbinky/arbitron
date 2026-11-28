package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionPinRepo_PinForResolutionReadsExactInvocationAndAttempt(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	pins := NewSessionPinRepo(db.DB)
	execs := NewNodeExecutionRepo(db.DB)
	inst, _ := seedSessionExec(t, db, "g1", 1, time.Now().UTC().Add(-time.Hour))
	inv := uuid.New()
	group := uuid.New()
	record := func(attempt int, pin string, gen int64) {
		e := &instance.NodeExecution{ID: uuid.New(), InstanceID: inst.ID, NodeID: "g1", Attempt: attempt + 1,
			Status: instance.NodeStatusSucceeded, StartedAt: time.Now().UTC(), LLMConversation: map[string]any{
				"kind": "group_resolution", "groupRunId": group.String(), "mergeIndex": 1, "attempt": attempt, "messages": []any{}}}
		require.NoError(t, execs.Create(ctx, e))
		require.NoError(t, execs.SetSessionState(ctx, e.ID, instance.SessionState{InvocationID: inv, PinRunner: strp(pin), Generation: gen}))
	}
	record(1, "mac-a", 1)
	record(1, "mac-b", 2)
	id1 := engine.GroupResolutionIdentity{GroupRunID: group, MergeIndex: 1, Attempt: 1}
	pin, ok, err := pins.PinForResolution(ctx, inv, id1)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, runner.RunnerID("mac-b"), pin)

	_, ok, err = pins.PinForResolution(ctx, inv, engine.GroupResolutionIdentity{GroupRunID: group, MergeIndex: 1, Attempt: 2})
	require.NoError(t, err)
	assert.False(t, ok, "attempt 2 never inherits attempt 1's pin despite sharing the invocation")
	_, ok, err = pins.PinForResolution(ctx, uuid.New(), id1)
	require.NoError(t, err)
	assert.False(t, ok, "another invocation (loop visit) is not this session")
}

func TestSessionPinRepo_PinForReadsNewestRecord(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	pins := NewSessionPinRepo(db.DB)
	execs := NewNodeExecutionRepo(db.DB)

	pin, ok, err := pins.PinFor(ctx, uuid.New(), "chat")
	require.NoError(t, err)
	assert.False(t, ok, "no record: first turn")
	assert.Empty(t, pin)

	inst, first := seedSessionExec(t, db, "chat", 1, time.Now().UTC().Add(-time.Hour))
	_, ok, err = pins.PinFor(ctx, inst.ID, "chat")
	require.NoError(t, err)
	assert.False(t, ok, "a record without a pin (pre-Phase-4 session)")

	require.NoError(t, execs.SetSessionState(ctx, first.ID, instance.SessionState{PinRunner: strp("mac-a"), Generation: 1}))
	pin, ok, err = pins.PinFor(ctx, inst.ID, "chat")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, runner.RunnerID("mac-a"), pin)

	second := &instance.NodeExecution{ID: uuid.New(), InstanceID: inst.ID, NodeID: "chat", Attempt: 2,
		Status: instance.NodeStatusSucceeded, StartedAt: time.Now().UTC(), LLMConversation: map[string]any{"messages": []any{}}}
	require.NoError(t, execs.Create(ctx, second))
	require.NoError(t, execs.SetSessionState(ctx, second.ID, instance.SessionState{PinRunner: strp("mac-b"), Generation: 1}))
	pin, _, err = pins.PinFor(ctx, inst.ID, "chat")
	require.NoError(t, err)
	assert.Equal(t, runner.RunnerID("mac-b"), pin, "the newest visit's pin wins")

	_, ok, err = pins.PinFor(ctx, inst.ID, "other-node")
	require.NoError(t, err)
	assert.False(t, ok)
}
