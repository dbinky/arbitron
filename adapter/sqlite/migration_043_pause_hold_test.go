package sqlite

import (
	"context"
	"database/sql"
	"testing"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigration043PauseHold(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()

	column := func() (typ string, notNull int, def sql.NullString) {
		t.Helper()
		require.NoError(t, db.DB.QueryRow(
			`SELECT type, "notnull", dflt_value FROM pragma_table_info('instances') WHERE name = 'pause_hold'`,
		).Scan(&typ, &notNull, &def))
		return typ, notNull, def
	}
	triggers := func() (n int) {
		t.Helper()
		require.NoError(t, db.DB.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND name = 'instances_clear_pause_hold' AND tbl_name = 'instances'`,
		).Scan(&n))
		return n
	}
	typ, notNull, def := column()
	assert.Equal(t, "TEXT", typ)
	assert.Zero(t, notNull, "the column is nullable")
	assert.False(t, def.Valid, "the column has no default")
	require.Equal(t, 1, triggers())

	repo := NewInstanceRepo(db.DB)
	paused := func(key string) uuid.UUID {
		t.Helper()
		run := &instance.Instance{
			ID:               uuid.New(),
			OwnerID:          uuid.MustParse("00000000-0000-0000-0000-000000000001"),
			WorkflowName:     "pause-hold",
			State:            instance.StatePaused,
			Priority:         instance.PriorityNormal,
			ModelPins:        map[string]string{},
			ModelPinsVersion: instance.ModelPinsVersionSnapshot,
		}
		require.NoError(t, repo.Create(ctx, run))
		_, err := db.DB.Exec(`UPDATE instances SET pause_hold = ? WHERE id = ?`, key, run.ID.String())
		require.NoError(t, err)
		return run.ID
	}
	holdOf := func(id uuid.UUID) sql.NullString {
		t.Helper()
		var hold sql.NullString
		require.NoError(t, db.DB.QueryRow(`SELECT pause_hold FROM instances WHERE id = ?`, id.String()).Scan(&hold))
		return hold
	}
	failed, other := paused("hold-failed"), paused("hold-other")
	require.NoError(t, repo.UpdateState(ctx, failed, instance.StateFailed))
	assert.False(t, holdOf(failed).Valid, "leaving paused clears the key")
	assert.Equal(t, sql.NullString{String: "hold-other", Valid: true}, holdOf(other))

	down, err := migrationsFS.ReadFile("migrations/043_instance_pause_hold.down.sql")
	require.NoError(t, err)
	_, err = db.DB.Exec(string(down))
	require.NoError(t, err)
	assert.Zero(t, triggers(), "the down migration drops the trigger")
	typ, _, _ = column()
	assert.Equal(t, "TEXT", typ, "the down migration retains the column")
}

// pauseHoldRuns creates paused runs carrying a key, and reads a run's key back.
func pauseHoldRuns(t *testing.T, db testDB) (*InstanceRepo, func(string) uuid.UUID, func(uuid.UUID) sql.NullString) {
	t.Helper()
	repo := NewInstanceRepo(db.DB)
	paused := func(key string) uuid.UUID {
		t.Helper()
		run := &instance.Instance{
			ID:               uuid.New(),
			OwnerID:          uuid.MustParse("00000000-0000-0000-0000-000000000001"),
			WorkflowName:     "pause-hold",
			State:            instance.StatePaused,
			Priority:         instance.PriorityNormal,
			ModelPins:        map[string]string{},
			ModelPinsVersion: instance.ModelPinsVersionSnapshot,
		}
		require.NoError(t, repo.Create(context.Background(), run))
		_, err := db.DB.Exec(`UPDATE instances SET pause_hold = ? WHERE id = ?`, key, run.ID.String())
		require.NoError(t, err)
		return run.ID
	}
	holdOf := func(id uuid.UUID) sql.NullString {
		t.Helper()
		var hold sql.NullString
		require.NoError(t, db.DB.QueryRow(`SELECT pause_hold FROM instances WHERE id = ?`, id.String()).Scan(&hold))
		return hold
	}
	return repo, paused, holdOf
}

func TestMigration043PauseHold_EveryExitClearsTheKey(t *testing.T) {
	db := setupTestDB(t)
	repo, paused, holdOf := pauseHoldRuns(t, db)
	for _, to := range []instance.State{
		instance.StateQueued, instance.StateRunning, instance.StateWaiting,
		instance.StateCompleted, instance.StateFailed, instance.StateCancelled,
	} {
		id := paused("hold")
		require.NoError(t, repo.UpdateState(context.Background(), id, to))
		assert.False(t, holdOf(id).Valid, "paused -> %s clears the key", to)
	}

	empty := paused("")
	require.True(t, holdOf(empty).Valid, "an empty key is still a key")
	require.NoError(t, repo.UpdateState(context.Background(), empty, instance.StateRunning))
	assert.False(t, holdOf(empty).Valid, "an empty key is cleared too")
}

func TestMigration043PauseHold_KeptWhileStillPaused(t *testing.T) {
	db := setupTestDB(t)
	_, paused, holdOf := pauseHoldRuns(t, db)
	want := sql.NullString{String: "hold", Valid: true}
	id := paused("hold")

	_, err := db.DB.Exec(`UPDATE instances SET state = ? WHERE id = ?`, string(instance.StatePaused), id.String())
	require.NoError(t, err)
	assert.Equal(t, want, holdOf(id), "writing paused again keeps the key")

	_, err = db.DB.Exec(`UPDATE instances SET priority = priority WHERE id = ?`, id.String())
	require.NoError(t, err)
	assert.Equal(t, want, holdOf(id), "a write that does not set state keeps the key")

	tx, err := db.DB.Begin()
	require.NoError(t, err)
	_, err = tx.Exec(`UPDATE instances SET state = ? WHERE id = ?`, string(instance.StateRunning), id.String())
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	assert.Equal(t, want, holdOf(id), "a rolled-back exit keeps the key")
}

func TestMigration043PauseHold_BulkWriteClearsOnlyRowsLeavingPaused(t *testing.T) {
	db := setupTestDB(t)
	_, paused, holdOf := pauseHoldRuns(t, db)
	leaving, staying := paused("hold-leaving"), paused("hold-staying")

	_, err := db.DB.Exec(`UPDATE instances SET state = CASE id WHEN ? THEN ? ELSE state END`,
		leaving.String(), string(instance.StateCancelled))
	require.NoError(t, err)
	assert.False(t, holdOf(leaving).Valid)
	assert.Equal(t, sql.NullString{String: "hold-staying", Valid: true}, holdOf(staying))
}
