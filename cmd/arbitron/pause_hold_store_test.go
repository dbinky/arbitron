package main

import (
	"context"
	"database/sql"
	"testing"
	"time"

	adapterconfig "github.com/arbitron/arbitron/adapter/config"
	"github.com/arbitron/arbitron/domain/identity"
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

// A pause operation the engine refuses writes no state, so the key stays.
func TestPauseHoldStore_RefusedOperationsKeepTheKey(t *testing.T) {
	ds := bootRootAt(t, keyFreeConfigRoot(t), &shippedCatalog{})
	ctx := adminCtxForLocalUser(t, ds)
	run := &instance.Instance{
		ID:               uuid.New(),
		OwnerID:          localDefaultUser,
		WorkflowName:     "pause-hold-refused",
		State:            instance.StateRunning,
		Priority:         instance.PriorityNormal,
		ModelPins:        map[string]string{},
		ModelPinsVersion: instance.ModelPinsVersionSnapshot,
	}
	require.NoError(t, ds.instanceRepo.Create(ctx, run))
	require.NoError(t, ds.eng.Pause(ctx, run.ID))
	_, err := ds.db.Exec(`UPDATE instances SET pause_hold = ? WHERE id = ?`, "hold-refused", run.ID.String())
	require.NoError(t, err)

	stranger := identity.WithIdentity(context.Background(), identity.Identity{
		UserID: uuid.New(), Username: "stranger", Role: identity.RoleUser,
	})
	require.Error(t, ds.eng.Resume(stranger, run.ID))
	require.Error(t, ds.eng.Cancel(stranger, run.ID))

	got, err := ds.instanceRepo.Get(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StatePaused, got.State)
	var hold sql.NullString
	require.NoError(t, ds.db.QueryRow(`SELECT pause_hold FROM instances WHERE id = ?`, run.ID.String()).Scan(&hold))
	assert.Equal(t, sql.NullString{String: "hold-refused", Valid: true}, hold)

	// METHOD-A5 gives plain Pause of a held paused run the key-replacement
	// path, so the refused pause is asserted on a run that cannot be paused.
	terminal := &instance.Instance{
		ID:               uuid.New(),
		OwnerID:          localDefaultUser,
		WorkflowName:     "pause-hold-refused",
		State:            instance.StateCancelled,
		Priority:         instance.PriorityNormal,
		ModelPins:        map[string]string{},
		ModelPinsVersion: instance.ModelPinsVersionSnapshot,
	}
	require.NoError(t, ds.instanceRepo.Create(ctx, terminal))
	_, err = ds.db.Exec(`UPDATE instances SET pause_hold = ? WHERE id = ?`, "hold-refused-terminal", terminal.ID.String())
	require.NoError(t, err)

	require.ErrorIs(t, ds.eng.Pause(ctx, terminal.ID), instance.ErrNotRunning)

	got, err = ds.instanceRepo.Get(ctx, terminal.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateCancelled, got.State)
	require.NoError(t, ds.db.QueryRow(`SELECT pause_hold FROM instances WHERE id = ?`, terminal.ID.String()).Scan(&hold))
	assert.Equal(t, sql.NullString{String: "hold-refused-terminal", Valid: true}, hold)
}

// A 043 that fails part-way stops the boot and leaves neither the column nor a
// ledger row behind, so a later boot can apply it whole.
func TestPauseHoldStore_FailedMigrationStopsBootAndRollsBack(t *testing.T) {
	configPath := prepareRootDB(t, "", true, func(t *testing.T, db *sql.DB) {
		_, err := db.Exec(`CREATE TRIGGER instances_clear_pause_hold
			AFTER UPDATE OF priority ON instances BEGIN SELECT 1; END`)
		require.NoError(t, err)
	})
	t.Setenv("ARBITRON_SAMPLES_SEED", "false")
	useFakeClaude(t)

	ds, err := initDomainWithModelDependencies(context.Background(), configPath, (&shippedCatalog{}).deps())
	if ds != nil {
		ds.Close(context.Background())
	}
	require.ErrorContains(t, err, "043_instance_pause_hold.up.sql")

	db := openRootDB(t, configPath)
	defer db.Close()
	var ledger, columns int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 43`).Scan(&ledger))
	assert.Zero(t, ledger)
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('instances') WHERE name = 'pause_hold'`).Scan(&columns))
	assert.Zero(t, columns)
}
