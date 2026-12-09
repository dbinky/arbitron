package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/instance"
)

func TestInstanceRepo_DirectPauseEligibility(t *testing.T) {
	for _, state := range []instance.State{
		instance.StateRunning, instance.StateWaiting, instance.StateQueued, instance.StatePaused,
		instance.StateCompleted, instance.StateFailed, instance.StateCancelled,
	} {
		t.Run(string(state), func(t *testing.T) {
			db := setupTestDB(t)
			repo := NewInstanceRepo(db.DB)
			ctx := context.Background()
			owner, err := NewUserRepo(db.DB).GetDefaultUser(ctx)
			require.NoError(t, err)
			run := newTestInstance(t, owner)
			run.State = state
			require.NoError(t, repo.Create(ctx, run))
			before, err := repo.Get(ctx, run.ID)
			require.NoError(t, err)

			err = repo.UpdateState(ctx, run.ID, instance.StatePaused)
			if state == instance.StateRunning || state == instance.StateWaiting {
				require.NoError(t, err)
				got, err := repo.Get(ctx, run.ID)
				require.NoError(t, err)
				require.Equal(t, instance.StatePaused, got.State)
			} else {
				require.ErrorIs(t, err, instance.ErrNotRunning)
				got, err := repo.Get(ctx, run.ID)
				require.NoError(t, err)
				require.Equal(t, before, got, "an ineligible pause must not change any stored field")
			}
		})
	}
}

func TestInstanceRepo_DirectPauseMissingOrExpired(t *testing.T) {
	db := setupTestDB(t)
	repo := NewInstanceRepo(db.DB)
	ctx := context.Background()
	require.ErrorIs(t, repo.UpdateState(ctx, uuid.New(), instance.StatePaused), instance.ErrNotRunning)
	owner, err := NewUserRepo(db.DB).GetDefaultUser(ctx)
	require.NoError(t, err)
	run := newTestInstance(t, owner)
	require.NoError(t, repo.Create(ctx, run))
	before, err := repo.Get(ctx, run.ID)
	require.NoError(t, err)
	expired, cancel := context.WithDeadline(ctx, time.Unix(1, 0))
	defer cancel()
	require.ErrorIs(t, repo.UpdateState(expired, run.ID, instance.StatePaused), context.DeadlineExceeded)
	got, err := repo.Get(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, before, got, "a failed write must leave the run unchanged")
}
