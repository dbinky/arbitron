package sqlite

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigration048_TransferSessionsAllowSessionDirection(t *testing.T) {
	db := setupTestDB(t)
	ins := `INSERT INTO transfer_sessions(token_hash,job_id,generation,runner_id,run_id,direction,expires_at,parts,created_at,
		resource_key,resource_owner,resource_generation,resource_token) VALUES(?,?,?,?,?,?,?,?,?,'run:run-1','mac-1',1,'7c9e6679-7425-40de-944b-e07fc1f90ae7')`
	h := strings.Repeat("a", 64)
	_, err := db.DB.Exec(ins, h, "job", 1, "mac-1", "run-1", "session", "2026-11-20T00:10:00Z", "{}", "2026-11-20T00:00:00Z")
	require.NoError(t, err, "session bundles ride the transfer endpoints")
	_, err = db.DB.Exec(ins, "b"+h[1:], "job", 1, "mac-1", "run-1", "push", "2026-11-20T00:10:00Z", "{}", "2026-11-20T00:00:00Z")
	require.NoError(t, err, "the Phase 3 directions still work")
	_, err = db.DB.Exec(ins, "c"+h[1:], "job", 1, "mac-1", "run-1", "sideways", "2026-11-20T00:10:00Z", "{}", "2026-11-20T00:00:00Z")
	assert.Error(t, err)
	var cols int
	require.NoError(t, db.DB.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('transfer_sessions') WHERE name IN
		('maintenance_operation_id','base_ref','bundle_hash','resource_key','resource_owner','resource_generation','resource_token')`).Scan(&cols))
	assert.Equal(t, 7, cols, "the rebuild keeps every 044 column")

	var n int
	require.NoError(t, db.DB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('idx_transfer_sessions_expiry','idx_transfer_sessions_job')`).Scan(&n))
	assert.Equal(t, 2, n, "the rebuild keeps both indexes")
}
