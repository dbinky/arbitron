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

func TestSessionPinRepo_ResolutionIdentityAndGenerationChooseThePin(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	inst, _ := seedSessionExec(t, db, "g1", 1, now.Add(-time.Hour))
	execs := NewNodeExecutionRepo(db.DB)
	pins := NewSessionPinRepo(db.DB)
	inv := uuid.New()
	id := engine.GroupResolutionIdentity{GroupRunID: uuid.New(), MergeIndex: 2, Attempt: 3}
	record := func(invocation uuid.UUID, identity engine.GroupResolutionIdentity, kind string, gen int64, at time.Time, pin *string) {
		e := &instance.NodeExecution{ID: uuid.New(), InstanceID: inst.ID, NodeID: "g1", Attempt: 1,
			Status: instance.NodeStatusSucceeded, StartedAt: at, LLMConversation: map[string]any{
				"kind": kind, "groupRunId": identity.GroupRunID.String(), "mergeIndex": identity.MergeIndex, "attempt": identity.Attempt}}
		require.NoError(t, execs.Create(ctx, e))
		require.NoError(t, execs.SetSessionState(ctx, e.ID, instance.SessionState{InvocationID: invocation, PinRunner: pin, Generation: gen}))
	}

	// A new row/attempt is not necessarily the newer committed session generation.
	record(inv, id, "group_resolution", 2, now.Add(-time.Minute), strp("exact-generation"))
	record(inv, id, "group_resolution", 1, now, strp("newer-row-but-old-generation"))
	for _, field := range []string{"kind", "group", "merge", "attempt", "invocation"} {
		otherID, otherInv, kind := id, inv, "group_resolution"
		switch field {
		case "kind":
			kind = "interactive_agent"
		case "group":
			otherID.GroupRunID = uuid.New()
		case "merge":
			otherID.MergeIndex++
		case "attempt":
			otherID.Attempt++
		case "invocation":
			otherInv = uuid.New()
		}
		record(otherInv, otherID, kind, 99, now.Add(time.Minute), strp("foreign-"+field))
	}
	pin, ok, err := pins.PinForResolution(ctx, inv, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, runner.RunnerID("exact-generation"), pin)

	// An explicitly unpinned newest generation must not resurrect an older pin.
	record(inv, id, "group_resolution", 3, now.Add(-2*time.Minute), nil)
	pin, ok, err = pins.PinForResolution(ctx, inv, id)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, pin)

	require.NoError(t, db.DB.Close())
	_, ok, err = pins.PinForResolution(ctx, inv, id)
	require.Error(t, err, "read errors must not become an unpinned first turn")
	assert.False(t, ok)
}
