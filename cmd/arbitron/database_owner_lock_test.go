package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/stretchr/testify/require"
)

// databaseOwnerLockConfig writes the real composition-root config for an
// arbitrary database path, the way maintenanceHoldConfig does for its fixed
// one. An empty hold flag path is not configured at all.
func databaseOwnerLockConfig(t *testing.T, root, workspaceDir, dbPath string) string {
	t.Helper()
	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(dbPath) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspaceDir) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n"
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	return configPath
}

// databaseOwnerLockWorkspace makes the workspace root and the one-node script
// workflow (ok.sh printing {}) the maintenance hold tests use.
func databaseOwnerLockWorkspace(t *testing.T, root string) string {
	t.Helper()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	writeMaintenanceHoldWorkflow(t, workspaceDir)
	return workspaceDir
}

// TestDatabaseOwnerLock_Root drives the real composition root: one arbitron
// process owns the database through the owner lock, a second boot of the same
// database is refused before it opens anything, and the refusal disappears
// once the owner closes (DBLOCK-S1).
func TestDatabaseOwnerLock_Root(t *testing.T) {
	ctx := context.Background()

	// --- Case one: a held lock refuses initDomain and startMCPStack before
	// the database file is created.
	root := t.TempDir()
	workspaceDir := databaseOwnerLockWorkspace(t, root)
	dbPath := filepath.Join(root, "arbitron.db")
	configPath := databaseOwnerLockConfig(t, root, workspaceDir, dbPath)

	held, err := adaptsqlite.AcquireOwner(dbPath)
	require.NoError(t, err)
	_, err = initDomain(ctx, configPath)
	require.ErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	_, err = startMCPStack(ctx, configPath, ModelDependencies{})
	require.ErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	require.NoFileExists(t, dbPath, "a refused start must open no database")
	require.NoError(t, held.Release())

	// --- Case two: a started stack owns the database; a second initDomain is
	// refused while the owner still runs its workflows.
	stackA, err := initDomain(ctx, configPath)
	require.NoError(t, err)
	t.Cleanup(func() { stackA.Close(ctx) })
	settleRunnerInventoryForTest(t, stackA)
	stackA.disableAutomaticDiscovery()
	require.NoError(t, stackA.Start(ctx))

	_, err = initDomain(ctx, configPath)
	require.ErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)

	id, started, err := stackA.eng.Trigger(adminCtxForLocalUser(t, stackA), "hold-wf", map[string]any{}, "normal")
	require.NoError(t, err)
	require.True(t, started)
	requireMaintenanceHoldCompleted(t, stackA, id)

	// --- Case three: once the owner closes, the same config boots again.
	stackA.Close(ctx)
	reopened, err := initDomain(ctx, configPath)
	require.NoError(t, err)
	t.Cleanup(func() { reopened.Close(ctx) })
	settleRunnerInventoryForTest(t, reopened)
	reopened.disableAutomaticDiscovery()
	require.NoError(t, reopened.Start(ctx))

	// --- Case four: a startup failure after the open (a workspace path that
	// is a regular file) releases the lock.
	root4 := t.TempDir()
	dbPath4 := filepath.Join(root4, "arbitron.db")
	wsFile4 := filepath.Join(root4, "workspace-is-a-file")
	require.NoError(t, os.WriteFile(wsFile4, []byte("not a directory\n"), 0o600))
	config4 := databaseOwnerLockConfig(t, root4, wsFile4, dbPath4)
	_, err = initDomain(ctx, config4)
	require.Error(t, err)
	require.NotErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	require.Contains(t, err.Error(), "workspace root")
	lock4, err := adaptsqlite.AcquireOwner(dbPath4)
	require.NoError(t, err, "a failed startup after the open must release the owner lock")
	require.NoError(t, lock4.Release())

	// --- Case five: an unopenable database fails with the open's error, and
	// the lock is free afterwards.
	root5 := t.TempDir()
	dbPath5 := filepath.Join(root5, "arbitron.db")
	require.NoError(t, os.WriteFile(dbPath5, []byte("this is not a sqlite database\n"), 0o600))
	config5 := databaseOwnerLockConfig(t, root5, filepath.Join(root5, "workspaces"), dbPath5)
	_, err = initDomain(ctx, config5)
	require.Error(t, err)
	require.NotErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	require.Contains(t, err.Error(), "opening database")
	lock5, err := adaptsqlite.AcquireOwner(dbPath5)
	require.NoError(t, err, "a failed open must release the owner lock")
	require.NoError(t, lock5.Release())

	// --- Case six: a relative database path resolves through the working
	// directory, and the absolute spelling contends with it.
	root6 := t.TempDir()
	dir6 := t.TempDir()
	t.Chdir(dir6)
	config6 := databaseOwnerLockConfig(t, root6, filepath.Join(root6, "workspaces"), "./arbitron.db")
	stack6, err := initDomain(ctx, config6)
	require.NoError(t, err)
	t.Cleanup(func() { stack6.Close(ctx) })
	settleRunnerInventoryForTest(t, stack6)
	stack6.disableAutomaticDiscovery()
	require.NoError(t, stack6.Start(ctx))
	_, err = adaptsqlite.AcquireOwner(filepath.Join(dir6, "arbitron.db"))
	require.ErrorIs(t, err, adaptsqlite.ErrDatabaseInUse, "the relative spelling must contend with its absolute form")
	stack6.Close(ctx)
	lock6, err := adaptsqlite.AcquireOwner(filepath.Join(dir6, "arbitron.db"))
	require.NoError(t, err)
	require.NoError(t, lock6.Release())

	// --- Case seven: <tmp>/link/../app.db with link a symlinked directory
	// opens the real file, and the real spelling contends with it.
	root7 := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root7, "real", "v1"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(root7, "real", "v1"), filepath.Join(root7, "link")))
	linked := filepath.Join(root7, "link") + "/../app.db"
	config7 := databaseOwnerLockConfig(t, root7, filepath.Join(root7, "workspaces"), linked)
	stack7, err := initDomain(ctx, config7)
	require.NoError(t, err)
	t.Cleanup(func() { stack7.Close(ctx) })
	settleRunnerInventoryForTest(t, stack7)
	stack7.disableAutomaticDiscovery()
	require.NoError(t, stack7.Start(ctx))
	require.FileExists(t, filepath.Join(root7, "real", "app.db"), "the database must open at the path the kernel resolves")
	_, err = adaptsqlite.AcquireOwner(filepath.Join(root7, "real", "app.db"))
	require.ErrorIs(t, err, adaptsqlite.ErrDatabaseInUse, "the symlinked spelling must contend with the real file")
	stack7.Close(ctx)
	lock7, err := adaptsqlite.AcquireOwner(filepath.Join(root7, "real", "app.db"))
	require.NoError(t, err)
	require.NoError(t, lock7.Release())

	// --- Case eight: a database path that is a final symlink locks and opens
	// the file it names, while the model-state key stays on the configured
	// path, exactly as today.
	root8 := t.TempDir()
	real8 := filepath.Join(root8, "real.db")
	alias8 := filepath.Join(root8, "alias.db")
	require.NoError(t, os.Symlink(real8, alias8))
	config8 := databaseOwnerLockConfig(t, root8, filepath.Join(root8, "workspaces"), alias8)
	stack8, err := initDomain(ctx, config8)
	require.NoError(t, err)
	t.Cleanup(func() { stack8.Close(ctx) })
	settleRunnerInventoryForTest(t, stack8)
	stack8.disableAutomaticDiscovery()
	require.NoError(t, stack8.Start(ctx))
	key8, err := os.ReadFile(alias8 + ".model-state.key")
	require.NoError(t, err, "the model-state key must stay on the configured path")
	require.NoFileExists(t, real8+".model-state.key")
	require.FileExists(t, real8, "the database itself opens at the symlink's target")
	require.FileExists(t, real8+".owner.lock", "the owner lock names the file Open uses")
	require.NoFileExists(t, alias8+".owner.lock")
	stack8.Close(ctx)

	stack8b, err := initDomain(ctx, config8)
	require.NoError(t, err)
	t.Cleanup(func() { stack8b.Close(ctx) })
	settleRunnerInventoryForTest(t, stack8b)
	stack8b.disableAutomaticDiscovery()
	require.NoError(t, stack8b.Start(ctx))
	key8b, err := os.ReadFile(alias8 + ".model-state.key")
	require.NoError(t, err)
	require.Equal(t, key8, key8b, "a second start must reuse the model-state key")
}

// TestOwnerLock_UnownedPeerOnlyInTests scans the package's non-test .go files:
// the unownedTestPeer seam may appear exactly once as its declaration and once
// as the single check that reads it, and nowhere else.
func TestOwnerLock_UnownedPeerOnlyInTests(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	declarations, reads := 0, 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		data, err := os.ReadFile(entry.Name())
		require.NoError(t, err)
		for _, line := range strings.Split(string(data), "\n") {
			if !strings.Contains(line, "unownedTestPeer") {
				continue
			}
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if strings.Contains(line, "unownedTestPeer bool") {
				declarations++
				continue
			}
			reads++
		}
	}
	require.Equal(t, 1, declarations, "unownedTestPeer needs exactly one declaration in a non-test file")
	require.Equal(t, 1, reads, "exactly one non-test check may read unownedTestPeer")
}

// TestDatabaseOwnerLock_RefusedPathForms covers bad database spellings
// through the real composition root: a SQLite connection-string form and a
// missing parent directory are refused before anything is opened, created or
// recovered, with an error that is not ErrDatabaseInUse.
func TestDatabaseOwnerLock_RefusedPathForms(t *testing.T) {
	ctx := context.Background()

	// A "file:" spelling is refused by initDomain, and nothing is created.
	root := t.TempDir()
	workspaceDir := databaseOwnerLockWorkspace(t, root)
	dbFile := filepath.Join(root, "f.db")
	configFile := databaseOwnerLockConfig(t, root, workspaceDir, "file:"+dbFile)
	_, err := initDomain(ctx, configFile)
	require.Error(t, err)
	require.NotErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	require.NoFileExists(t, dbFile, "a refused database spelling must open no database")
	require.NoFileExists(t, dbFile+".owner.lock", "a refused database spelling must take no lock")

	// A "?" spelling is refused by startMCPStack (the standalone `arbitron
	// mcp` boot) the same way.
	rootQ := t.TempDir()
	workspaceQ := databaseOwnerLockWorkspace(t, rootQ)
	qdb := filepath.Join(rootQ, "q.db") + "?mode=ro"
	configQ := databaseOwnerLockConfig(t, rootQ, workspaceQ, qdb)
	_, err = startMCPStack(ctx, configQ, ModelDependencies{})
	require.Error(t, err)
	require.NotErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	require.NoFileExists(t, filepath.Join(rootQ, "q.db"), "a refused database spelling must open no database")
	require.NoFileExists(t, filepath.Join(rootQ, "q.db.owner.lock"), "a refused database spelling must take no lock")

	// A missing parent directory is refused and never created.
	rootM := t.TempDir()
	workspaceM := databaseOwnerLockWorkspace(t, rootM)
	configM := databaseOwnerLockConfig(t, rootM, workspaceM, filepath.Join(rootM, "nodir", "x.db"))
	_, err = initDomain(ctx, configM)
	require.Error(t, err)
	require.NotErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)
	require.NoDirExists(t, filepath.Join(rootM, "nodir"), "a refused start must not create the database's directory")
}

// TestDatabaseOwnerLock_CommandsRefuseEachOther covers the headline behaviour
// end to end: while a booted stack owns the database, every other command
// that opens it (a second serve, the standalone mcp stack, and `connection
// validate`'s assembly through its own HOME config) is refused, and the
// lock is free again once the owner closes.
func TestDatabaseOwnerLock_CommandsRefuseEachOther(t *testing.T) {
	ctx := context.Background()

	root := t.TempDir()
	workspaceDir := databaseOwnerLockWorkspace(t, root)
	dbPath := filepath.Join(root, "arbitron.db")
	configPath := databaseOwnerLockConfig(t, root, workspaceDir, dbPath)

	stack, err := initDomain(ctx, configPath)
	require.NoError(t, err)
	t.Cleanup(func() { stack.Close(ctx) })
	settleRunnerInventoryForTest(t, stack)
	stack.disableAutomaticDiscovery()
	require.NoError(t, stack.Start(ctx))

	// A second serve boot on the same config is refused.
	_, err = initDomain(ctx, configPath)
	require.ErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)

	// So is the standalone MCP stack.
	_, err = startMCPStack(ctx, configPath, ModelDependencies{})
	require.ErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)

	// And so is `connection validate`, through its own HOME config naming
	// the same database.
	home := t.TempDir()
	t.Setenv("HOME", home)
	homeDir := filepath.Join(home, ".arbitron")
	require.NoError(t, os.MkdirAll(homeDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(homeDir, "config.yaml"), []byte("database:\n  path: "+dbPath+"\n"), 0o600))
	_, _, err = buildValidateDeps(ctx)
	require.ErrorIs(t, err, adaptsqlite.ErrDatabaseInUse)

	// Once the owner closes, the lock is free again.
	stack.Close(ctx)
	held, err := adaptsqlite.AcquireOwner(dbPath)
	require.NoError(t, err, "after the owner closes the lock must be free")
	require.NoError(t, held.Release())
}
