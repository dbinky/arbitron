package engine_test

import (
	"context"
	"testing"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Schedule the other operation at the storage boundary, after Pause's
// authorized read. All state writes and subsequent reads use real SQLite.
type pauseWriteRaceRepo struct {
	instance.InstanceRepository
	beforePause func()
}

func (r *pauseWriteRaceRepo) UpdateState(ctx context.Context, id uuid.UUID, state instance.State) error {
	if state == instance.StatePaused && r.beforePause != nil {
		r.beforePause()
	}
	return r.InstanceRepository.UpdateState(ctx, id, state)
}

func TestPauseTerminalRace_PreservesWinningTerminalState(t *testing.T) {
	for _, initial := range []instance.State{instance.StateRunning, instance.StateWaiting} {
		for _, terminal := range []instance.State{instance.StateCancelled, instance.StateCompleted, instance.StateFailed} {
			t.Run(string(initial)+"/"+string(terminal), func(t *testing.T) {
				ctx := context.Background()
				db, err := adaptsqlite.Open(":memory:")
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, db.Close()) })
				require.NoError(t, adaptsqlite.RunMigrations(db))
				instances := adaptsqlite.NewInstanceRepo(db)
				owner, err := adaptsqlite.NewUserRepo(db).GetDefaultUser(ctx)
				require.NoError(t, err)
				ctx = identity.WithIdentity(ctx, identity.Identity{UserID: owner, Role: identity.RoleUser})
				run := &instance.Instance{
					ID: uuid.New(), OwnerID: owner, WorkflowName: "pause-race", State: initial,
					Priority: instance.PriorityNormal, ModelPins: map[string]string{},
					ModelPinsVersion: instance.ModelPinsVersionSnapshot,
				}
				require.NoError(t, instances.Create(ctx, run))
				repo := &pauseWriteRaceRepo{InstanceRepository: instances}
				bus := newMockEventBus()
				eng := engine.NewEngine(nil, repo, nil, nil, nil, nil, bus, newMockQueueManager(), nil, "")
				eng.SetSpawnLinks(instances)
				var winning *instance.Instance
				repo.beforePause = func() {
					switch terminal {
					case instance.StateCancelled:
						require.NoError(t, eng.Cancel(ctx, run.ID))
					case instance.StateCompleted:
						require.NoError(t, instances.SetCompleted(ctx, run.ID))
					case instance.StateFailed:
						require.NoError(t, instances.SetFailed(ctx, run.ID, "failed-node"))
					}
					winning, err = instances.Get(ctx, run.ID)
					require.NoError(t, err)
				}

				assert.ErrorIs(t, eng.Pause(ctx, run.ID), instance.ErrNotRunning)
				got, err := instances.Get(ctx, run.ID)
				require.NoError(t, err)
				assert.Equal(t, winning, got, "a stale pause must preserve the entire winning terminal row")
				assert.Empty(t, bus.eventsOfType(run.ID, "instance.paused"))
			})
		}
	}
}
