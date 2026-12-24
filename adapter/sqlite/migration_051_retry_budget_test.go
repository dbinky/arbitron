package sqlite

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rowsOf renders every row a query returns, so two points in time can be compared.
func rowsOf(t *testing.T, db *sql.DB, query string) [][]any {
	t.Helper()
	rows, err := db.Query(query)
	require.NoError(t, err)
	defer rows.Close()
	cols, err := rows.Columns()
	require.NoError(t, err)
	var out [][]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(ptrs...))
		out = append(out, vals)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestMigration051_RetryBudgetRoundTrip(t *testing.T) {
	ctx := context.Background()
	db := historyDB(t)
	for v := 40; v <= 50; v++ {
		applyAs(t, db, upFile(t, v), v)
	}

	// Old-format rows, written with migration 046's columns only.
	for _, row := range []struct {
		attempt, exhausted int
		notBefore          any
	}{
		{attempt: 1, exhausted: 1},
		{attempt: 2, exhausted: 0, notBefore: "2030-01-02T03:04:05Z"},
	} {
		run, inv := seedOpenInvocation(t, db)
		x := failedAttempt(run, "A", 1)
		require.NoError(t, NewNodeExecutionRepo(db).Create(ctx, x))
		_, err := db.Exec(`INSERT INTO node_retry_progress (invocation_id, attempt, retry_not_before, exhausted, last_execution_id) VALUES (?, ?, ?, ?, ?)`,
			inv.String(), row.attempt, row.notBefore, row.exhausted, x.ID.String())
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO node_retry_failures (invocation_id, attempt, execution_id, payload_hash) VALUES (?, 1, ?, ?)`,
			inv.String(), x.ID.String(), "hash-"+x.ID.String())
		require.NoError(t, err)
	}

	const (
		progressQ   = `SELECT invocation_id, attempt, retry_not_before, exhausted, last_execution_id FROM node_retry_progress ORDER BY invocation_id`
		failuresQ   = `SELECT invocation_id, attempt, execution_id, payload_hash FROM node_retry_failures ORDER BY invocation_id, attempt`
		executionsQ = `SELECT * FROM node_executions ORDER BY id`
		newColumnsQ = `SELECT name, type, "notnull", dflt_value FROM pragma_table_info('node_retry_progress') WHERE name IN ('budget','reopened') ORDER BY name`
		budgetsQ    = `SELECT budget, reopened FROM node_retry_progress ORDER BY invocation_id`
	)
	wantColumns := [][]any{
		{"budget", "INTEGER", int64(0), nil},
		{"reopened", "INTEGER", int64(1), "0"},
	}
	progress, failures, executions := rowsOf(t, db, progressQ), rowsOf(t, db, failuresQ), rowsOf(t, db, executionsQ)
	require.Len(t, progress, 2)
	require.Len(t, failures, 2)
	preserved := func() {
		t.Helper()
		assert.Equal(t, progress, rowsOf(t, db, progressQ))
		assert.Equal(t, failures, rowsOf(t, db, failuresQ))
		assert.Equal(t, executions, rowsOf(t, db, executionsQ))
	}

	require.NoError(t, RunMigrations(db))
	assert.Equal(t, 1, countRows(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version = 51`))
	require.Equal(t, wantColumns, rowsOf(t, db, newColumnsQ))
	assert.Equal(t, [][]any{{nil, int64(0)}, {nil, int64(0)}}, rowsOf(t, db, budgetsQ))
	preserved()
	upgraded := schemaOf(t, db)
	assert.Equal(t, freshSchema(t), upgraded)
	require.NoError(t, RunMigrations(db), "a second pass is a no-op")
	assert.Equal(t, upgraded, schemaOf(t, db))
	assert.Equal(t, allVersions(t), appliedVersions(t, db))
	preserved()

	_, err := db.Exec(`UPDATE node_retry_progress SET budget = 5, reopened = 2 WHERE exhausted = 1`)
	require.NoError(t, err)
	down, err := migrationsFS.ReadFile("migrations/051_retry_budget.down.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(down))
	require.NoError(t, err)
	assert.Empty(t, rowsOf(t, db, newColumnsQ))
	preserved()
	assert.Empty(t, rowsOf(t, db, `PRAGMA foreign_key_check`))

	_, err = db.Exec(`DELETE FROM schema_migrations WHERE version = 51`)
	require.NoError(t, err)
	require.NoError(t, RunMigrations(db))
	assert.Equal(t, wantColumns, rowsOf(t, db, newColumnsQ))
	assert.Equal(t, upgraded, schemaOf(t, db))
	preserved()
}
