package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
)

// The sample fixture one sample workflow (a manifest plus one script file) and
// one shipped _lib file, the smallest source a start can seed.
const holdSeedSampleName = "hold-sample"
const holdSeedLibRel = "hold-lib.md"

const holdSeedSampleManifest = `{
  "name": "hold-sample",
  "description": "one script node a held start must not seed",
  "inputs": [],
  "nodes": [
    {"id": "ok", "type": "script", "entrypoint": true,
     "config": {"scriptFile": "ok.sh"}}
  ],
  "edges": []
}`

var holdSeedSampleScript = []byte("printf 'ok\\n'\n")
var holdSeedLibBytes = []byte("# a shipped shared library file\n")

// The id-less private workflow the held-start backfill case boots against.
const holdLegacyManifest = `{
  "name": "hold-legacy",
  "description": "an id-less private workflow",
  "inputs": [],
  "nodes": [
    {"id": "t1", "type": "transform", "entrypoint": true,
     "config": {"operations": [{"variable": "done", "operation": "set", "value": true}]}}
  ],
  "edges": []
}`

// holdSeedSource writes the sample source directory: one sample workflow with
// a supporting script file and one _lib file.
func holdSeedSource(t *testing.T) string {
	t.Helper()
	sourceDir := t.TempDir()
	sampleDir := filepath.Join(sourceDir, holdSeedSampleName)
	require.NoError(t, os.MkdirAll(sampleDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(sampleDir, "workflow.json"), []byte(holdSeedSampleManifest), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(sampleDir, "ok.sh"), holdSeedSampleScript, 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(sourceDir, "_lib"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "_lib", holdSeedLibRel), holdSeedLibBytes, 0o644))
	return sourceDir
}

// holdBootConfig writes a local-mode config with sample seeding enabled from
// sourceDir. An empty holdFlagPath omits queue.holdflagpath entirely.
func holdBootConfig(t *testing.T, root, workspaceDir, sourceDir, holdFlagPath string) string {
	t.Helper()
	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspaceDir) + "\n" +
		"samples:\n  seed: true\n  sourcedir: " + yamlQuote(sourceDir) + "\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n"
	if holdFlagPath != "" {
		cfg += "  holdflagpath: " + yamlQuote(holdFlagPath) + "\n"
	}
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	return configPath
}

// requireHoldSeedAbsent pins that a held start wrote nothing of the sample
// fixture: no shared workflow folder, no shared _lib file, no seed-ledger
// entry, and a Load of the sample answers not-found.
func requireHoldSeedAbsent(t *testing.T, workspaceDir string, ds *domainStack) {
	t.Helper()
	_, err := os.Stat(filepath.Join(workspaceDir, "shared", holdSeedSampleName))
	require.True(t, os.IsNotExist(err), "a held start must not create the sample's shared folder")
	_, err = os.Stat(filepath.Join(workspaceDir, "shared", "_lib", holdSeedLibRel))
	require.True(t, os.IsNotExist(err), "a held start must not seed the shared library file")
	if data, rerr := os.ReadFile(filepath.Join(workspaceDir, ".samples_seeded")); rerr == nil {
		require.NotContains(t, string(data), holdSeedSampleName, "the seed ledger must not name the sample")
		require.NotContains(t, string(data), "@lib/"+holdSeedLibRel, "the seed ledger must not name the library file")
	} else {
		require.True(t, os.IsNotExist(rerr), "reading the seed ledger: %v", rerr)
	}
	_, err = ds.workflowSvc.Load(adminCtxForLocalUser(t, ds), holdSeedSampleName)
	require.ErrorIs(t, err, workflow.ErrNotFound, "a held start must leave the sample not-found")
}

// requireHoldSeedPresent pins that a clear start seeded the fixture exactly:
// the _lib file and the sample's supporting file carry the source's bytes, the
// manifest carries the authored fields plus a stamped id, and the ledger names
// both. The held cases fail to seed because of the hold, not because the
// fixture cannot.
func requireHoldSeedPresent(t *testing.T, workspaceDir string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(workspaceDir, "shared", "_lib", holdSeedLibRel))
	require.NoError(t, err, "a clear start must seed the shared library file")
	require.Equal(t, string(holdSeedLibBytes), string(got))
	got, err = os.ReadFile(filepath.Join(workspaceDir, "shared", holdSeedSampleName, "ok.sh"))
	require.NoError(t, err, "a clear start must seed the sample's supporting file")
	require.Equal(t, string(holdSeedSampleScript), string(got))
	raw, err := os.ReadFile(filepath.Join(workspaceDir, "shared", holdSeedSampleName, "workflow.json"))
	require.NoError(t, err, "a clear start must seed the sample's manifest")
	var wf workflow.Workflow
	require.NoError(t, json.Unmarshal(raw, &wf))
	require.Equal(t, holdSeedSampleName, wf.Name)
	require.Len(t, wf.Nodes, 1)
	require.Equal(t, "ok", wf.Nodes[0].ID)
	require.Empty(t, wf.Edges)
	require.NotEqual(t, uuid.Nil, wf.ID, "a seeded manifest must carry a stamped id")
	ledger, err := os.ReadFile(filepath.Join(workspaceDir, ".samples_seeded"))
	require.NoError(t, err, "a clear start must record the seed ledger")
	require.Contains(t, string(ledger), holdSeedSampleName)
	require.Contains(t, string(ledger), "@lib/"+holdSeedLibRel)
}

// TestMaintenanceHold_HeldStartWritesNothing drives the real composition root:
// while the maintenance flag file exists, a start (serve or standalone MCP)
// seeds no sample workflow and no library file and migrates no flat store,
// while the rest of startup still runs; with the flag gone or the path unset
// the same steps run as today.
func TestMaintenanceHold_HeldStartWritesNothing(t *testing.T) {
	ctx := context.Background()

	t.Run("held start, standalone mcp, then a clear start seeds", func(t *testing.T) {
		root := t.TempDir()
		workspaceDir := filepath.Join(root, "workspaces")
		require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
		flagPath := filepath.Join(root, "maintenance-hold")
		// The flag names no token: while held, nobody may write.
		require.NoError(t, os.WriteFile(flagPath, []byte("{\"by\":\"boot-test\",\"reason\":\"held start\"}\n"), 0o600))
		sourceDir := holdSeedSource(t)
		configPath := holdBootConfig(t, root, workspaceDir, sourceDir, flagPath)

		// Case, held: initDomain then Start succeed and write nothing.
		ds, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(context.Background()) })
		ds.disableAutomaticDiscovery()
		require.NoError(t, ds.Start(ctx))
		requireHoldSeedAbsent(t, workspaceDir, ds)
		ds.Close(context.Background())

		// Case, the standalone MCP path: the same workspace, still held.
		mcpStack, err := startMCPStack(ctx, configPath, ModelDependencies{})
		require.NoError(t, err)
		t.Cleanup(func() { mcpStack.Close(context.Background()) })
		requireHoldSeedAbsent(t, workspaceDir, mcpStack)
		mcpStack.Close(context.Background())

		// Case, the fixture seeds: remove the flag, start again.
		require.NoError(t, os.Remove(flagPath))
		clear, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		t.Cleanup(func() { clear.Close(context.Background()) })
		clear.disableAutomaticDiscovery()
		require.NoError(t, clear.Start(ctx))
		requireHoldSeedPresent(t, workspaceDir)
	})

	// The seeding skip reads the hold live for each pass: a stack whose
	// initDomain ran held seeds at Start once the flag is gone, without a new
	// initDomain.
	t.Run("a flag removed before Start lets the second seed pass run", func(t *testing.T) {
		root := t.TempDir()
		workspaceDir := filepath.Join(root, "workspaces")
		require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
		flagPath := filepath.Join(root, "maintenance-hold")
		require.NoError(t, os.WriteFile(flagPath, []byte("{\"by\":\"boot-test\",\"reason\":\"held start\"}\n"), 0o600))
		sourceDir := holdSeedSource(t)
		configPath := holdBootConfig(t, root, workspaceDir, sourceDir, flagPath)

		ds, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(context.Background()) })
		ds.disableAutomaticDiscovery()
		requireHoldSeedAbsent(t, workspaceDir, ds)

		require.NoError(t, os.Remove(flagPath))
		require.NoError(t, ds.Start(ctx))
		requireHoldSeedPresent(t, workspaceDir)
	})

	t.Run("held start leaves a flat store in place", func(t *testing.T) {
		root := t.TempDir()
		workspaceDir := filepath.Join(root, "workspaces")
		require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
		flatDir := filepath.Join(workspaceDir, "flat-wf")
		require.NoError(t, os.MkdirAll(flatDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(flatDir, "workflow.json"), []byte(`{"name":"flat-wf"}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(flatDir, "extra.txt"), []byte("data-flat-wf"), 0o644))
		flagPath := filepath.Join(root, "maintenance-hold")
		require.NoError(t, os.WriteFile(flagPath, []byte("held\n"), 0o600))
		configPath := maintenanceHoldConfig(t, root, workspaceDir, flagPath)

		ds, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(context.Background()) })
		ds.disableAutomaticDiscovery()
		require.NoError(t, ds.Start(ctx))

		// Held: the folder stays at the workspace root and no marker is written.
		_, err = os.Stat(filepath.Join(flatDir, "workflow.json"))
		require.NoError(t, err, "a held start must leave the flat workflow folder in place")
		_, err = os.Stat(filepath.Join(workspaceDir, flatStoreMarker))
		require.True(t, os.IsNotExist(err), "a held start must not write the flat-store marker")
		ds.Close(context.Background())

		// Clear: the folder moves into the default user's private scope.
		require.NoError(t, os.Remove(flagPath))
		clear, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		t.Cleanup(func() { clear.Close(context.Background()) })
		clear.disableAutomaticDiscovery()
		require.NoError(t, clear.Start(ctx))
		_, err = os.Stat(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "flat-wf", "workflow.json"))
		require.NoError(t, err, "a start without the flag must migrate the flat store")
		_, err = os.Stat(filepath.Join(flatDir, "workflow.json"))
		require.True(t, os.IsNotExist(err), "the migrated folder must leave the workspace root")
	})

	t.Run("the rest of startup still runs while held", func(t *testing.T) {
		root := t.TempDir()
		workspaceDir := filepath.Join(root, "workspaces")
		require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
		writeWorkflow(t, workspaceDir, "hold-legacy", holdLegacyManifest)
		flagPath := filepath.Join(root, "maintenance-hold")
		require.NoError(t, os.WriteFile(flagPath, []byte("held\n"), 0o600))
		configPath := maintenanceHoldConfig(t, root, workspaceDir, flagPath)

		ds, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(context.Background()) })
		ds.disableAutomaticDiscovery()
		require.NoError(t, ds.Start(ctx))

		// The registry backfill is not skipped: the workflow loads, and the
		// engine accepts a trigger of the name (it refuses a name with no
		// registry row), which the hold then leaves queued.
		wf, err := ds.workflowSvc.Load(adminCtxForLocalUser(t, ds), "hold-legacy")
		require.NoError(t, err, "a held start must still load a workflow on disk")
		require.Equal(t, "hold-legacy", wf.Name)
		id, started, err := ds.eng.Trigger(adminCtxForLocalUser(t, ds), "hold-legacy", map[string]any{}, "normal")
		require.NoError(t, err, "the held backfill must register the name so a trigger is accepted")
		require.False(t, started)
		require.Equal(t, instance.StateQueued, maintenanceHoldRow(t, ds, id).State)
	})

	t.Run("an unset hold path does not stop seeding", func(t *testing.T) {
		root := t.TempDir()
		workspaceDir := filepath.Join(root, "workspaces")
		require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
		// A flag file exists at the path the other cases used, but the config
		// does not name it: nothing is skipped.
		flagPath := filepath.Join(root, "maintenance-hold")
		require.NoError(t, os.WriteFile(flagPath, []byte("held\n"), 0o600))
		sourceDir := holdSeedSource(t)
		configPath := holdBootConfig(t, root, workspaceDir, sourceDir, "")

		ds, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(context.Background()) })
		ds.disableAutomaticDiscovery()
		require.NoError(t, ds.Start(ctx))
		requireHoldSeedPresent(t, workspaceDir)
	})
}
