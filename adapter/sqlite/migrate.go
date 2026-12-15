package sqlite

import (
	"database/sql"
	"embed"
	"fmt"
	"sort"
	"strings"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// RunMigrations applies all pending up-migrations to the given SQLite database.
// It tracks applied versions in a schema_migrations table.
func RunMigrations(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ'))
	)`)
	if err != nil {
		return fmt.Errorf("creating schema_migrations table: %w", err)
	}

	if err := remapEpicMigrations(db); err != nil {
		return err
	}

	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("reading migrations directory: %w", err)
	}

	var upFiles []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".up.sql") {
			upFiles = append(upFiles, e.Name())
		}
	}
	sort.Strings(upFiles)

	for _, name := range upFiles {
		var versionNum int
		if _, err := fmt.Sscanf(name, "%d_", &versionNum); err != nil {
			return fmt.Errorf("parsing version from %s: %w", name, err)
		}

		var exists int
		err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version = ?", versionNum).Scan(&exists)
		if err != nil {
			return fmt.Errorf("checking migration version %d: %w", versionNum, err)
		}
		if exists > 0 {
			continue
		}

		content, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("reading migration %s: %w", name, err)
		}

		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("beginning transaction for migration %d: %w", versionNum, err)
		}

		if _, err := tx.Exec(string(content)); err != nil {
			tx.Rollback()
			return fmt.Errorf("executing migration %s: %w", name, err)
		}

		if _, err := tx.Exec("INSERT INTO schema_migrations (version) VALUES (?)", versionNum); err != nil {
			tx.Rollback()
			return fmt.Errorf("recording migration %d: %w", versionNum, err)
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("committing migration %d: %w", versionNum, err)
		}
	}

	return nil
}

// The remote-runners epic numbered its migrations 040-048 before main's
// 040_cascade_pause and 041_interactive_turns existed; the merge renumbered
// them 042-050. A database that ran the epic records 040-048 for the epic's
// content. Its first migration created node_invocations and none created
// interactive_turns (main's 041), so version 40 with node_invocations and
// without interactive_turns identifies the epic history. Every merged
// database that has node_invocations ran 041 first, so it is never remapped.
const (
	epicFirstVersion = 40
	epicLastVersion  = 48
	epicVersionShift = 2
)

// remapEpicMigrations moves an epic database's recorded versions 040-048 to
// 042-050 in one transaction, highest first so no two rows collide; main's
// 040 and 041 then run as pending migrations.
func remapEpicMigrations(db *sql.DB) error {
	// Main's 040 adds instances.paused_by_instance_id. When it is present the
	// recorded 040 is main's: either a main database, or an epic upgrade
	// interrupted after the remap and main's 040, before main's 041. Neither
	// may be remapped (again).
	var has40, invocations, turns, main040 int
	if err := db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM schema_migrations WHERE version = ?),
		(SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'node_invocations'),
		(SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'interactive_turns'),
		(SELECT COUNT(*) FROM pragma_table_info('instances') WHERE name = 'paused_by_instance_id')`,
		epicFirstVersion).Scan(&has40, &invocations, &turns, &main040); err != nil {
		return fmt.Errorf("checking for the epic migration history: %w", err)
	}
	if has40 == 0 || invocations == 0 || turns > 0 || main040 > 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("beginning epic migration remap: %w", err)
	}
	for v := epicLastVersion; v >= epicFirstVersion; v-- {
		if _, err := tx.Exec(`UPDATE schema_migrations SET version = ? WHERE version = ?`, v+epicVersionShift, v); err != nil {
			tx.Rollback()
			return fmt.Errorf("remapping epic migration %d: %w", v, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing epic migration remap: %w", err)
	}
	return nil
}
