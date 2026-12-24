package sqlite

import (
	"database/sql"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// notificationTypesBefore043 are the types migration 039's CHECK admits.
var notificationTypesBefore043 = []string{
	"needs_interaction", "failed", "completed",
	"schedule_skipped", "schedule_missed",
	"conflict_resolution", "profile_refuses_triggers",
}

// openAtVersion builds a database with only the up migrations up to version.
func openAtVersion(t *testing.T, version int) *sql.DB {
	t.Helper()
	db, err := Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`CREATE TABLE schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ'))
	)`)
	require.NoError(t, err)
	entries, err := migrationsFS.ReadDir("migrations")
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".up.sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		var v int
		_, err := fmt.Sscanf(name, "%d_", &v)
		require.NoError(t, err)
		if v > version {
			continue
		}
		content, err := migrationsFS.ReadFile("migrations/" + name)
		require.NoError(t, err)
		_, err = db.Exec(string(content))
		require.NoError(t, err, name)
		_, err = db.Exec(`INSERT INTO schema_migrations (version) VALUES (?)`, v)
		require.NoError(t, err)
	}
	return db
}

// notificationRows renders every pre-043 column of every row, ordered by ID.
func notificationRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT id || '|' || COALESCE(instance_id, 'NULL') || '|' || type || '|' || workflow_name
		|| '|' || read || '|' || dismissed || '|' || created_at || '|' || updated_at FROM notifications ORDER BY id`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var row string
		require.NoError(t, rows.Scan(&row))
		out = append(out, row)
	}
	require.NoError(t, rows.Err())
	return out
}

func seedOldNotifications(t *testing.T, db *sql.DB) {
	t.Helper()
	instID := seedInstance(t, testDB{DB: db}, seedUser(t, testDB{DB: db}, "notif-mig"), "failed")
	for i, typ := range notificationTypesBefore043 {
		var instance any
		if i%2 == 0 {
			instance = instID.String()
		}
		_, err := db.Exec(`INSERT INTO notifications
			(id, instance_id, type, workflow_name, read, dismissed, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, '2026-01-02T03:04:05Z', '2026-01-03T03:04:05Z')`,
			fmt.Sprintf("n-%d", i), instance, typ, "wf-"+typ, i%2, (i+1)%2)
		require.NoError(t, err, typ)
	}
}

func insertRawNotification(db *sql.DB, id, typ string) error {
	_, err := db.Exec(`INSERT INTO notifications (id, type) VALUES (?, ?)`, id, typ)
	return err
}

func assertNotificationIndexes(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, idx := range []string{"idx_notifications_active", "idx_notifications_instance"} {
		var count int
		require.NoError(t, db.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND tbl_name='notifications' AND name = ?`, idx,
		).Scan(&count))
		assert.Equalf(t, 1, count, "index %s", idx)
	}
}

func runDown043(t *testing.T, db *sql.DB) {
	t.Helper()
	down, err := os.ReadFile("migrations/043_notification_message.down.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(down))
	require.NoError(t, err)
	_, err = db.Exec(`DELETE FROM schema_migrations WHERE version = 43`)
	require.NoError(t, err)
}

func TestMigration043_UpKeepsRowsAndAdmitsExpiring(t *testing.T) {
	db := openAtVersion(t, 42)
	seedOldNotifications(t, db)
	before := notificationRows(t, db)
	require.Len(t, before, len(notificationTypesBefore043))

	require.NoError(t, RunMigrations(db))

	assert.Equal(t, before, notificationRows(t, db))
	var withMessage int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE message <> ''`).Scan(&withMessage))
	assert.Zero(t, withMessage)
	assertNotificationIndexes(t, db)
	assert.NoError(t, insertRawNotification(db, "new", "workspaces_expiring"))
	assert.ErrorContains(t, insertRawNotification(db, "bad", "nonsense"), "CHECK constraint")
}

func TestMigration043_DownThenUp(t *testing.T) {
	db := openAtVersion(t, 42)
	seedOldNotifications(t, db)
	require.NoError(t, RunMigrations(db))
	before := notificationRows(t, db)
	_, err := db.Exec(`INSERT INTO notifications (id, type, message) VALUES ('new', 'workspaces_expiring', '3 workspaces')`)
	require.NoError(t, err)

	runDown043(t, db)

	assert.Equal(t, before, notificationRows(t, db), "only workspaces_expiring rows are dropped")
	assertNotificationIndexes(t, db)
	assert.ErrorContains(t, insertRawNotification(db, "refused", "workspaces_expiring"), "CHECK constraint")
	_, err = db.Exec(`SELECT message FROM notifications`)
	require.NoError(t, err, "down keeps the added column")

	require.NoError(t, RunMigrations(db))

	assert.Equal(t, before, notificationRows(t, db))
	assertNotificationIndexes(t, db)
	assert.NoError(t, insertRawNotification(db, "again", "workspaces_expiring"))
}
