package sqlite

import (
	"context"
	"testing"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var _ instance.InteractiveWaitCompleter = (*QueueRepo)(nil)

func TestCompleteInteractiveWaitAtNode_WaitingAtNodeStoresVariablesAndQueues(t *testing.T) {
	db := setupTestDB(t)
	instRepo := NewInstanceRepo(db.DB)
	queueRepo := NewQueueRepo(db.DB)
	id := parentAt(t, instRepo, "work", instance.StateWaiting)

	ok, err := queueRepo.CompleteInteractiveWaitAtNode(context.Background(), id, "work", map[string]any{"work": map[string]any{"summary": "done"}})
	require.NoError(t, err)
	assert.True(t, ok)

	got, err := instRepo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateQueued, got.State)
	assert.Equal(t, map[string]any{"summary": "done"}, got.Variables["work"])
	assert.Nil(t, got.QueuedAt, "queued_at is left as the unconditional pair left it")
}

func TestCompleteInteractiveWaitAtNode_LostRaceLeavesRunUntouched(t *testing.T) {
	cases := map[string]struct {
		node  string
		state instance.State
	}{
		"cancelled": {"work", instance.StateCancelled},
		"paused":    {"work", instance.StatePaused},
		"completed": {"work", instance.StateCompleted},
		"failed":    {"work", instance.StateFailed},
		"running":   {"work", instance.StateRunning},
		"queued":    {"work", instance.StateQueued},
		"elsewhere": {"later", instance.StateWaiting},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			db := setupTestDB(t)
			instRepo := NewInstanceRepo(db.DB)
			queueRepo := NewQueueRepo(db.DB)
			id := parentAt(t, instRepo, tc.node, tc.state)
			before, err := instRepo.Get(context.Background(), id)
			require.NoError(t, err)

			ok, err := queueRepo.CompleteInteractiveWaitAtNode(context.Background(), id, "work", map[string]any{"work": "late"})
			require.NoError(t, err)
			assert.False(t, ok)

			got, err := instRepo.Get(context.Background(), id)
			require.NoError(t, err)
			assert.Equal(t, tc.state, got.State)
			assert.Equal(t, before.Variables, got.Variables, "a losing completion must not write variables")
		})
	}
}

func TestCompleteInteractiveWaitAtNode_EmptyNodeRefused(t *testing.T) {
	db := setupTestDB(t)
	instRepo := NewInstanceRepo(db.DB)
	queueRepo := NewQueueRepo(db.DB)
	id := parentAt(t, instRepo, "work", instance.StateWaiting)

	ok, err := queueRepo.CompleteInteractiveWaitAtNode(context.Background(), id, "", map[string]any{})
	require.Error(t, err)
	assert.False(t, ok)
	got, _ := stateAndQueuedAt(t, instRepo, id)
	assert.Equal(t, instance.StateWaiting, got)
}
