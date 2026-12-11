package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/stretchr/testify/require"
)

// TestBuildValidateDeps_OwnsTheDatabase drives the production assembly of
// `arbitron connection validate`: it takes the database owner lock before it
// opens the database, holds it until the caller runs the returned cleanup,
// and releases it on every failure path inside the assembly (DBLOCK-S1).
func TestBuildValidateDeps_OwnsTheDatabase(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".arbitron")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	dbPath := filepath.Join(dir, "arbitron.db")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("database:\n  path: "+dbPath+"\n"), 0o600))
	ctx := context.Background()

	// --- A held lock refuses buildValidateDeps before the database file is
	// created.
	held, err := adaptsqlite.AcquireOwner(dbPath)
	require.NoError(t, err)
	_, _, err = buildValidateDeps(ctx)
	require.ErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	require.NoFileExists(t, dbPath, "a refused validate must open no database")
	require.NoError(t, held.Release())

	// --- A successful buildValidateDeps holds the lock until its cleanup
	// runs. Store a connection while it is open so a master key is needed
	// afterwards.
	t.Setenv("ARBITRON_MASTER_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x5d}, 32)))
	deps, cleanup, err := buildValidateDeps(ctx)
	require.NoError(t, err)
	_, err = adaptsqlite.AcquireOwner(dbPath)
	require.ErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	conn := provider.Connection{Name: "lr", Provider: "lunaroute", BaseURL: "https://gw.lunaroute.com/v1/"}
	require.NoError(t, deps.store.Create(ctx, conn, "lr_cli_key"))

	// After the cleanup the lock is free again.
	cleanup()
	held, err = adaptsqlite.AcquireOwner(dbPath)
	require.NoError(t, err)
	require.NoError(t, held.Release())

	// --- A failure after the acquire (a malformed master key, with a
	// connection present so the key is needed) releases the lock.
	t.Setenv("ARBITRON_MASTER_KEY", "not-base64!!")
	_, _, err = buildValidateDeps(ctx)
	require.Error(t, err)
	require.NotErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	held, err = adaptsqlite.AcquireOwner(dbPath)
	require.NoError(t, err)
	require.NoError(t, held.Release())
}

// TestBuildValidateDeps_RefusedDatabasePath covers bad database spellings
// through `connection validate`'s assembly: a SQLite connection-string form
// and a missing parent directory are refused before the database is opened,
// with an error that is not ErrDatabaseInUse, and nothing is created.
func TestBuildValidateDeps_RefusedDatabasePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".arbitron")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	ctx := context.Background()

	writeConfig := func(dbPath string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("database:\n  path: "+dbPath+"\n"), 0o600))
	}

	// A "file:" spelling is refused, and neither the database nor a lock
	// file appears.
	dbFile := filepath.Join(dir, "f.db")
	writeConfig("file:" + dbFile)
	_, _, err := buildValidateDeps(ctx)
	require.Error(t, err)
	require.NotErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	require.NoFileExists(t, dbFile, "a refused validate must open no database")
	require.NoFileExists(t, dbFile+".owner.lock", "a refused validate must take no lock")

	// A missing parent directory is refused and never created.
	writeConfig(filepath.Join(dir, "nodir", "x.db"))
	_, _, err = buildValidateDeps(ctx)
	require.Error(t, err)
	require.NotErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	require.NoDirExists(t, filepath.Join(dir, "nodir"), "a refused validate must not create the database's directory")
}

// TestBuildValidateDeps_CleanupIsSafeToRunTwice pins the returned cleanup's
// robustness: a caller that runs it twice must not corrupt the release, and
// the owner lock must be free afterwards.
func TestBuildValidateDeps_CleanupIsSafeToRunTwice(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".arbitron")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	dbPath := filepath.Join(dir, "arbitron.db")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("database:\n  path: "+dbPath+"\n"), 0o600))
	t.Setenv("ARBITRON_MASTER_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x5d}, 32)))
	ctx := context.Background()

	_, cleanup, err := buildValidateDeps(ctx)
	require.NoError(t, err)
	cleanup()
	cleanup()
	held, err := adaptsqlite.AcquireOwner(dbPath)
	require.NoError(t, err, "after the cleanup runs the owner lock must be free")
	require.NoError(t, held.Release())
}
