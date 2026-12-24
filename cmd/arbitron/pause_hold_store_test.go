package main

import (
	"context"
	"database/sql"
	"testing"
	"time"

	adapterconfig "github.com/arbitron/arbitron/adapter/config"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPauseHoldStore_Root(t *testing.T) {
	configPath := keyFreeConfigRoot(t)
	_, err := adapterconfig.Load(configPath)
	require.NoError(t, err)
	t.Setenv("ARBITRON_SAMPLES_SEED", "false")
	useFakeClaude(t)

	ds, err := initDomainWithModelDependencies(context.Background(), configPath, (&shippedCatalog{}).deps())
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })

	var applied int
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 43`).Scan(&applied))
	require.Equal(t, 1, applied, "a fresh database records migration 043")

	ctx := adminCtxForLocalUser(t, ds)
	holdOf := func(id uuid.UUID) sql.NullString {
		t.Helper()
		var hold sql.NullString
		require.NoError(t, ds.db.QueryRow(`SELECT pause_hold FROM instances WHERE id = ?`, id.String()).Scan(&hold))
		return hold
	}
	pausedRun := func(key string) uuid.UUID {
		t.Helper()
		run := &instance.Instance{
			ID:               uuid.New(),
			OwnerID:          localDefaultUser,
			WorkflowName:     "pause-hold-root",
			State:            instance.StateRunning,
			Priority:         instance.PriorityNormal,
			ModelPins:        map[string]string{},
			ModelPinsVersion: instance.ModelPinsVersionSnapshot,
		}
		require.NoError(t, ds.instanceRepo.Create(ctx, run))
		until := time.Now().Add(time.Hour)
		require.NoError(t, ds.instanceRepo.SetWaiting(ctx, run.ID, &until))
		require.NoError(t, ds.eng.Pause(ctx, run.ID))
		assert.False(t, holdOf(run.ID).Valid, "pause_hold defaults to NULL")
		_, err := ds.db.Exec(`UPDATE instances SET pause_hold = ? WHERE id = ?`, key, run.ID.String())
		require.NoError(t, err)
		require.Equal(t, sql.NullString{String: key, Valid: true}, holdOf(run.ID))
		return run.ID
	}

	resumed := pausedRun("hold-resume")
	cancelled := pausedRun("hold-cancel")
	require.NoError(t, ds.eng.Resume(ctx, resumed))
	require.NoError(t, ds.eng.Cancel(ctx, cancelled))

	for id, want := range map[uuid.UUID]instance.State{
		resumed:   instance.StateWaiting,
		cancelled: instance.StateCancelled,
	} {
		got, err := ds.instanceRepo.Get(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, want, got.State)
		assert.False(t, holdOf(id).Valid, "leaving paused for %s clears the key", want)
	}
}
