package sqlite

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The remote-runners epic shipped its migrations as 040-048 before main's
// 040_cascade_pause and 041_interactive_turns existed. The merge renumbered
// them 042-050. A database that ran the epic records versions 040-048 for
// that content; it must upgrade to the merged history, not skip main's two
// migrations and re-run its own.

// applyAs runs one embedded migration file and records it as version v.
func applyAs(t *testing.T, db *sql.DB, file string, v int) {
	t.Helper()
	content, err := migrationsFS.ReadFile("migrations/" + file)
	require.NoError(t, err)
	_, err = db.Exec(string(content))
	require.NoError(t, err, file)
	_, err = db.Exec("INSERT INTO schema_migrations (version) VALUES (?)", v)
	require.NoError(t, err)
}

// upFile returns the embedded up-migration with the given version.
func upFile(t *testing.T, v int) string {
	t.Helper()
	entries, err := migrationsFS.ReadDir("migrations")
	require.NoError(t, err)
	prefix := fmt.Sprintf("%03d_", v)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) && strings.HasSuffix(e.Name(), ".up.sql") {
			return e.Name()
		}
	}
	t.Fatalf("no up-migration %03d", v)
	return ""
}

// historyDB opens an empty database with migrations 001-039 applied.
func historyDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "h.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ')))`)
	require.NoError(t, err)
	for v := 1; v <= 39; v++ {
		applyAs(t, db, upFile(t, v), v)
	}
	return db
}

func appliedVersions(t *testing.T, db *sql.DB) []int {
	t.Helper()
	rows, err := db.Query(`SELECT version FROM schema_migrations`)
	require.NoError(t, err)
	defer rows.Close()
	var vs []int
	for rows.Next() {
		var v int
		require.NoError(t, rows.Scan(&v))
		vs = append(vs, v)
	}
	sort.Ints(vs)
	return vs
}

func schemaOf(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.Query(`SELECT type, name, coalesce(sql,'') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	require.NoError(t, err)
	defer rows.Close()
	var b strings.Builder
	var tables []string
	for rows.Next() {
		var typ, name, s string
		require.NoError(t, rows.Scan(&typ, &name, &s))
		fmt.Fprintf(&b, "%s %s\n", typ, name)
		if typ == "table" {
			tables = append(tables, name)
		}
	}
	require.NoError(t, rows.Err())
	// Columns as a set per table: an ALTER-added column lands last, so the
	// order may differ from a fresh database while the schema is the same.
	for _, tbl := range tables {
		cols, err := db.Query(`SELECT name, type, "notnull", coalesce(dflt_value,''), pk FROM pragma_table_info(?)`, tbl)
		require.NoError(t, err)
		var defs []string
		for cols.Next() {
			var name, typ, dflt string
			var notnull, pk int
			require.NoError(t, cols.Scan(&name, &typ, &notnull, &dflt, &pk))
			defs = append(defs, fmt.Sprintf("%s %s nn=%d d=%s pk=%d", name, typ, notnull, dflt, pk))
		}
		cols.Close()
		sort.Strings(defs)
		fmt.Fprintf(&b, "%s: %s\n", tbl, strings.Join(defs, ", "))
	}
	return b.String()
}

func freshSchema(t *testing.T) string {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "fresh.db"))
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, RunMigrations(db))
	return schemaOf(t, db)
}

func allVersions(t *testing.T) []int {
	t.Helper()
	entries, err := migrationsFS.ReadDir("migrations")
	require.NoError(t, err)
	var vs []int
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".up.sql") {
			var v int
			_, err := fmt.Sscanf(e.Name(), "%d_", &v)
			require.NoError(t, err)
			vs = append(vs, v)
		}
	}
	sort.Ints(vs)
	return vs
}

func TestRunMigrations_UpgradesAnEpicDatabase(t *testing.T) {
	for _, last := range []int{40, 44, 48} { // partial and complete epic histories
		t.Run(fmt.Sprintf("epic applied 040-%03d", last), func(t *testing.T) {
			db := historyDB(t)
			for v := 40; v <= last; v++ {
				applyAs(t, db, upFile(t, v+2), v) // the epic's content under its own number
			}
			require.NoError(t, RunMigrations(db))
			require.Equal(t, allVersions(t), appliedVersions(t, db))
			require.Equal(t, freshSchema(t), schemaOf(t, db), "an upgraded epic database has the fresh schema")
			require.NoError(t, RunMigrations(db), "a second start is a no-op")
			require.Equal(t, allVersions(t), appliedVersions(t, db))
		})
	}
}

func TestRunMigrations_UpgradesAMainDatabase(t *testing.T) {
	db := historyDB(t)
	applyAs(t, db, upFile(t, 40), 40)
	applyAs(t, db, upFile(t, 41), 41)
	require.NoError(t, RunMigrations(db))
	require.Equal(t, allVersions(t), appliedVersions(t, db))
	require.Equal(t, freshSchema(t), schemaOf(t, db))
}

func TestRunMigrations_PreMergeDatabaseIsNotRemapped(t *testing.T) {
	db := historyDB(t) // stopped at 039 on either side
	require.NoError(t, RunMigrations(db))
	require.Equal(t, allVersions(t), appliedVersions(t, db))
	require.Equal(t, freshSchema(t), schemaOf(t, db))
}

// A crash after the remap and main's 040, before main's 041, leaves 040
// recorded, the epic tables present and interactive_turns absent: the same
// signature as an epic database. The next start must finish the upgrade,
// not remap again.
func TestRunMigrations_EpicUpgradeInterruptedAfterMain040Resumes(t *testing.T) {
	for _, last := range []int{44, 48} {
		t.Run(fmt.Sprintf("epic applied 040-%03d", last), func(t *testing.T) {
			db := historyDB(t)
			for v := 40; v <= last; v++ {
				applyAs(t, db, upFile(t, v+2), v)
			}
			require.NoError(t, remapEpicMigrations(db))
			applyAs(t, db, upFile(t, 40), 40) // main's 040 committed; the crash comes before 041
			require.NoError(t, RunMigrations(db))
			require.Equal(t, allVersions(t), appliedVersions(t, db))
			require.Equal(t, freshSchema(t), schemaOf(t, db))
		})
	}
}
