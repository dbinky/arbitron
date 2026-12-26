package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A full migration run costs seconds under the race detector, which is most of
// the deadline many tests give their whole body. migratedTemplate runs the real
// migrations once per test binary; each test then loads a private copy.
var migratedTemplate = sync.OnceValues(func() ([]byte, error) {
	db, err := Open(":memory:")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if err := RunMigrations(db); err != nil {
		return nil, err
	}
	var image []byte
	err = rawSQLiteConn(db, func(c serializableConn) error {
		image, err = c.Serialize()
		return err
	})
	return image, err
})

type serializableConn interface {
	Serialize() ([]byte, error)
	Deserialize([]byte) error
}

func rawSQLiteConn(db *sql.DB, fn func(serializableConn) error) error {
	conn, err := db.Conn(context.Background())
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(driverConn any) error {
		c, ok := driverConn.(serializableConn)
		if !ok {
			return fmt.Errorf("sqlite driver %T cannot serialize", driverConn)
		}
		return fn(c)
	})
}

// openMigratedMemoryDB returns a private, fully migrated in-memory database.
// Open limits the pool to one connection, so the loaded copy stays in use.
func openMigratedMemoryDB(t *testing.T) *sql.DB {
	t.Helper()
	image, err := migratedTemplate()
	require.NoError(t, err)
	db, err := Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	require.NoError(t, rawSQLiteConn(db, func(c serializableConn) error { return c.Deserialize(image) }))
	// Loading the image replaces the database, resetting its own settings.
	for _, pragma := range []string{"PRAGMA secure_delete=ON", "PRAGMA synchronous=NORMAL"} {
		_, err = db.Exec(pragma)
		require.NoError(t, err)
	}
	return db
}

// The copy must be indistinguishable from a freshly migrated database, and
// private to its test.
func TestMigratedTemplateMatchesFreshMigration(t *testing.T) {
	fresh, err := Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { fresh.Close() })
	require.NoError(t, RunMigrations(fresh))
	copied := openMigratedMemoryDB(t)

	for _, query := range []string{
		`SELECT type || ' ' || name || ' ' || COALESCE(sql, '') FROM sqlite_master ORDER BY type, name`,
		`SELECT CAST(version AS TEXT) FROM schema_migrations ORDER BY version`,
		`SELECT username || ' ' || role FROM users ORDER BY username`,
		`PRAGMA foreign_keys`,
		`PRAGMA secure_delete`,
		`PRAGMA synchronous`,
		`PRAGMA journal_mode`,
		`PRAGMA busy_timeout`,
	} {
		assert.Equal(t, queryStrings(t, fresh, query), queryStrings(t, copied, query), query)
	}
	require.NoError(t, RunMigrations(copied), "a copy has nothing left to migrate")

	_, err = copied.Exec(`DELETE FROM users`)
	require.NoError(t, err)
	assert.NotEmpty(t, queryStrings(t, openMigratedMemoryDB(t), `SELECT username FROM users`), "copies are independent")
}

func queryStrings(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.Query(query)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

type templateSchemaObject struct {
	Type    string
	Name    string
	TblName string
	SQL     sql.NullString
}

func schemaObjects(t *testing.T, db *sql.DB) []templateSchemaObject {
	t.Helper()
	rows, err := db.Query(`SELECT type, name, tbl_name, sql FROM sqlite_schema WHERE type IN ('table', 'index') ORDER BY type, name`)
	require.NoError(t, err)
	defer rows.Close()
	var out []templateSchemaObject
	for rows.Next() {
		var o templateSchemaObject
		require.NoError(t, rows.Scan(&o.Type, &o.Name, &o.TblName, &o.SQL))
		out = append(out, o)
	}
	require.NoError(t, rows.Err())
	return out
}

// A copy must carry every migration and schema object of a fresh database, and
// writes to one copy must not reach another or the template it came from.
func TestMigratedTemplate_CopyIsFullyMigratedAndPrivate(t *testing.T) {
	reference, err := Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { reference.Close() })
	require.NoError(t, RunMigrations(reference))

	wantVersions := appliedVersions(t, reference)
	require.Contains(t, wantVersions, 51)
	var wantLatest int
	require.NoError(t, reference.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&wantLatest))
	require.Equal(t, 51, wantLatest)

	const usersQuery = `SELECT username || ' ' || role FROM users ORDER BY username`
	wantSchema := schemaObjects(t, reference)
	wantUsers := queryStrings(t, reference, usersQuery)
	require.NotEmpty(t, wantUsers)

	checkCopy := func(label string, db *sql.DB) {
		t.Helper()
		versions := appliedVersions(t, db)
		assert.Equalf(t, wantVersions, versions, "%s migration versions", label)
		assert.Containsf(t, versions, 51, "%s has migration 051", label)
		var latest int
		require.NoErrorf(t, db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&latest), "%s latest migration", label)
		assert.Equalf(t, wantLatest, latest, "%s latest migration", label)
		assert.Equalf(t, wantSchema, schemaObjects(t, db), "%s schema", label)
		assert.Equalf(t, []string{"budget", "reopened"},
			queryStrings(t, db, `SELECT name FROM pragma_table_info('node_retry_progress') WHERE name IN ('budget','reopened') ORDER BY name`),
			"%s retry budget columns", label)
		assert.Equalf(t, wantUsers, queryStrings(t, db, usersQuery), "%s seeded users", label)
	}

	first := setupTestDB(t).DB
	second := setupTestDB(t).DB
	checkCopy("first copy", first)
	checkCopy("second copy", second)

	res, err := first.Exec(`DELETE FROM users`)
	require.NoError(t, err)
	affected, err := res.RowsAffected()
	require.NoError(t, err)
	assert.Equal(t, int64(len(wantUsers)), affected, "deleting seeded users affects the expected row count")
	assert.Empty(t, queryStrings(t, first, usersQuery), "first copy's seeded users are deleted")
	assert.Equal(t, wantUsers, queryStrings(t, second, usersQuery), "second copy keeps its seeded users")

	third := setupTestDB(t).DB
	checkCopy("third copy after write", third)
}
