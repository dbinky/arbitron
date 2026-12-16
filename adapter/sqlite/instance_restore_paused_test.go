package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/instance"
)

// TestInstanceRepo_RestorePausedOnlyFromPaused pins G-17's storage half: a
// resume write applies only to a row that is still paused, and on any other
// state it writes nothing and reports ErrNotPaused.
func TestInstanceRepo_RestorePausedOnlyFromPaused(t *testing.T) {
	queuedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	restores := []instance.PauseRestore{
		{State: instance.StateRunning},
		{State: instance.StateWaiting},
		{State: instance.StateQueued, QueuedAt: queuedAt},
		{State: instance.StateFailed, FailedNodeID: "hook"},
	}
	for _, from := range []instance.State{
		instance.StatePaused, instance.StateRunning, instance.StateWaiting, instance.StateQueued,
		instance.StateCompleted, instance.StateFailed, instance.StateCancelled,
	} {
		for _, restore := range restores {
			t.Run(string(from)+"->"+string(restore.State), func(t *testing.T) {
				db := setupTestDB(t)
				repo := NewInstanceRepo(db.DB)
				ctx := context.Background()
				owner, err := NewUserRepo(db.DB).GetDefaultUser(ctx)
				require.NoError(t, err)
				run := newTestInstance(t, owner)
				run.State = from
				require.NoError(t, repo.Create(ctx, run))
				before, err := repo.Get(ctx, run.ID)
				require.NoError(t, err)

				err = repo.RestorePaused(ctx, run.ID, restore)
				got, gerr := repo.Get(ctx, run.ID)
				require.NoError(t, gerr)
				if from != instance.StatePaused {
					require.ErrorIs(t, err, instance.ErrNotPaused)
					require.Equal(t, before, got, "a refused restore must write nothing")
					return
				}
				require.NoError(t, err)
				require.Equal(t, restore.State, got.State)
				switch restore.State {
				case instance.StateQueued:
					require.NotNil(t, got.QueuedAt)
					require.True(t, queuedAt.Equal(*got.QueuedAt))
				case instance.StateFailed:
					require.NotNil(t, got.FailedNodeID)
					require.Equal(t, "hook", *got.FailedNodeID)
					require.NotNil(t, got.CompletedAt)
				}
			})
		}
	}
}

func TestInstanceRepo_RestorePausedRejectsUnsupportedTarget(t *testing.T) {
	db := setupTestDB(t)
	repo := NewInstanceRepo(db.DB)
	ctx := context.Background()
	owner, err := NewUserRepo(db.DB).GetDefaultUser(ctx)
	require.NoError(t, err)
	run := newTestInstance(t, owner)
	run.State = instance.StatePaused
	require.NoError(t, repo.Create(ctx, run))

	for _, to := range []instance.State{instance.StatePaused, instance.StateCancelled, instance.StateCompleted, ""} {
		require.Error(t, repo.RestorePaused(ctx, run.ID, instance.PauseRestore{State: to}))
	}
	got, err := repo.Get(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, instance.StatePaused, got.State)
}
