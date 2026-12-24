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
