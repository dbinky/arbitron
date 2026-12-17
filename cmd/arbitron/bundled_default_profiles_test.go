package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"

	adapterconfig "github.com/arbitron/arbitron/adapter/config"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/stretchr/testify/require"
)

// keyFreeConfigRoot is generatedConfigRoot without a master key: no key is
// written into the test and none comes from the environment. A boot with no
// connections needs no key (adaptcrypto.RequireMasterKeyIfConnections).
func keyFreeConfigRoot(t *testing.T) (configPath string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ARBITRON_MASTER_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := t.TempDir()
	ws := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(ws, 0o700))
	t.Setenv("ARBITRON_DATABASE_PATH", filepath.Join(root, "arbitron.db"))
	t.Setenv("ARBITRON_WORKSPACE_PATH", ws)
	t.Setenv("ARBITRON_LOGGING_FILE", filepath.Join(root, "arbitron.log"))
	return filepath.Join(root, "config.yaml")
}

// ephemeralMasterKey sets ARBITRON_MASTER_KEY to the base64 encoding of 32
// random bytes read at test run time, for the one boot that stores a
// connection, which the startup check requires a key for. The key is never
// written into the source.
func ephemeralMasterKey(t *testing.T) {
	t.Helper()
	raw := make([]byte, 32)
	_, err := rand.Read(raw)
	require.NoError(t, err)
	t.Setenv("ARBITRON_MASTER_KEY", base64.StdEncoding.EncodeToString(raw))
}

// prepareRootDB lays out a key-free install root and prepares its database
// before the first boot of this release. When configYAML is not empty it is
// written to the config path; otherwise adapterconfig.Load generates the
// fresh-install file. The file-backed database beside the config is opened
// with adaptsqlite.Open and migrated. When legacy is set the database is then
// returned to migration 041, the schema the release before this one shipped:
// 42 must be the highest recorded version (so a later migration forces a
// review of this fixture), the 042 down file runs and version 42 is deleted.
// seed, when not nil, runs on that database (raw SQL for the marker and
// profile_seed_pending rows, the profile repo for profiles) before it closes.
func prepareRootDB(t *testing.T, configYAML string, legacy bool, seed func(*testing.T, *sql.DB)) (configPath string) {
	t.Helper()
	configPath = keyFreeConfigRoot(t)
	if configYAML != "" {
		require.NoError(t, os.WriteFile(configPath, []byte(configYAML), 0600))
	} else {
		_, err := adapterconfig.Load(configPath)
		require.NoError(t, err)
		require.FileExists(t, configPath, "a fresh install writes the shipped default config")
	}
	db, err := adaptsqlite.Open(os.Getenv("ARBITRON_DATABASE_PATH"))
	require.NoError(t, err)
	require.NoError(t, adaptsqlite.RunMigrations(db))
	if legacy {
		var highest int
		require.NoError(t, db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&highest))
		require.Equal(t, 42, highest, "this fixture rolls the database back to migration 041; a later migration needs a review of it")
		down, err := os.ReadFile(filepath.Join("..", "..", "adapter", "sqlite", "migrations", "042_profile_default_seed.down.sql"))
		require.NoError(t, err)
		_, err = db.Exec(string(down))
		require.NoError(t, err)
		_, err = db.Exec(`DELETE FROM schema_migrations WHERE version = 42`)
		require.NoError(t, err)
	}
	if seed != nil {
		seed(t, db)
	}
	require.NoError(t, db.Close())
	return configPath
}

// bootRootAt boots the real composition root on the given config file and
// database with only the install paths, the claude binary and the catalog
// transport replaced, and starts it. It is used to boot a prepared root and
// to restart any root on the same config and database (close the previous
// stack first).
func bootRootAt(t *testing.T, configPath string, catalog *shippedCatalog) *domainStack {
	t.Helper()
	t.Setenv("ARBITRON_SAMPLES_SEED", "false")
	useFakeClaude(t)
	ds, err := initDomainWithModelDependencies(context.Background(), configPath, catalog.deps())
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	require.NoError(t, ds.Start(context.Background()))
	return ds
}

// recordDefaultSeeds records every alias in profile_default_seed with the
// given source, offered before this boot.
func recordDefaultSeeds(t *testing.T, db *sql.DB, source string, aliases ...string) {
	t.Helper()
	for _, alias := range aliases {
		_, err := db.Exec(`INSERT INTO profile_default_seed (alias, offered_at, source, config_json) VALUES (?, ?, ?, NULL)`,
			alias, time.Now().UTC().Format(time.RFC3339), source)
		require.NoError(t, err)
	}
}

// pendingSeedRow reads one alias's pending seed JSON, or "" when the alias has
// no pending row.
func pendingSeedRow(t *testing.T, db *sql.DB, alias string) string {
	t.Helper()
	var body sql.NullString
	require.NoError(t, db.QueryRow(`SELECT profile_json FROM profile_seed_pending WHERE alias = ?`, alias).Scan(&body))
	if !body.Valid {
		return ""
	}
	return body.String
}

// defaultSeedSource reads the alias's profile_default_seed source, or "" when
// the alias has no record row.
func defaultSeedSource(t *testing.T, db *sql.DB, alias string) string {
	t.Helper()
	var source sql.NullString
	require.NoError(t, db.QueryRow(`SELECT source FROM profile_default_seed WHERE alias = ?`, alias).Scan(&source))
	if !source.Valid {
		return ""
	}
	return source.String
}
