package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const maintenanceHoldWorkflow = `{
  "name": "hold-wf",
  "description": "one script node behind the queue hold",
  "inputs": [],
  "nodes": [
    {"id": "ok", "type": "script", "entrypoint": true,
     "config": {"scriptFile": "ok.sh"}}
  ],
  "edges": []
}`

// maintenanceHoldConfig writes the real composition-root config. An empty
// holdFlagPath omits the key, exercising the disabled default.
func maintenanceHoldConfig(t *testing.T, root, workspaceDir, holdFlagPath string) string {
	t.Helper()
	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspaceDir) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n"
	if holdFlagPath != "" {
		cfg += "  holdflagpath: " + yamlQuote(holdFlagPath) + "\n"
	}
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	return configPath
}

func writeMaintenanceHoldWorkflow(t *testing.T, workspaceDir string) {
	t.Helper()
	writeWorkflow(t, workspaceDir, "hold-wf", maintenanceHoldWorkflow)
	dir := filepath.Join(workspaceDir, "users", localDefaultUser.String(), "hold-wf")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ok.sh"), []byte("printf '{}\\n'\n"), 0o600))
}

func maintenanceHoldRow(t *testing.T, ds *domainStack, id uuid.UUID) *instance.Instance {
	t.Helper()
	inst, err := ds.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	return inst
}

func requireMaintenanceHoldCompleted(t *testing.T, ds *domainStack, id uuid.UUID) {
	t.Helper()
	require.Eventually(t, func() bool {
		inst, err := ds.instanceRepo.Get(context.Background(), id)
		return err == nil && inst.State == instance.StateCompleted
	}, 10*time.Second, 25*time.Millisecond, "the row must run once the hold clears")
	require.Equal(t, instance.StateCompleted, maintenanceHoldRow(t, ds, id).State)
}

// TestMaintenanceHold_QueueStartsNothing_Root drives the real initDomain/Start
// stack: a held flag file keeps a triggered row queued through the persisted
// SQLite row, restarting with the flag still present admits nothing, a restart
// with it already gone drains, and an unset path behaves as today.
func TestMaintenanceHold_QueueStartsNothing_Root(t *testing.T) {
	ctx := context.Background()

	t.Run("held then clear", func(t *testing.T) {
		root := t.TempDir()
		workspaceDir := filepath.Join(root, "workspaces")
		require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
		flagPath := filepath.Join(root, "maintenance-hold")
		require.NoError(t, os.WriteFile(flagPath, []byte("held\n"), 0o600))
		writeMaintenanceHoldWorkflow(t, workspaceDir)
		configPath := maintenanceHoldConfig(t, root, workspaceDir, flagPath)

		ds, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		settleRunnerInventoryForTest(t, ds)
		t.Cleanup(func() { ds.Close(context.Background()) })
		ds.disableAutomaticDiscovery()
		require.NoError(t, ds.Start(ctx))

		triggerCtx := adminCtxForLocalUser(t, ds)
		id, started, err := ds.eng.Trigger(triggerCtx, "hold-wf", map[string]any{}, "normal")
		require.NoError(t, err)
		require.False(t, started, "a held queue must not start the fresh admission")
		require.Equal(t, instance.StateQueued, maintenanceHoldRow(t, ds, id).State)
		require.Never(t, func() bool {
			inst, err := ds.instanceRepo.Get(context.Background(), id)
			return err == nil && inst.State != instance.StateQueued
		}, 3*time.Second, 25*time.Millisecond, "the persisted row must stay queued while the flag exists")
		require.Equal(t, instance.StateQueued, maintenanceHoldRow(t, ds, id).State)

		require.NoError(t, os.Remove(flagPath))
		requireMaintenanceHoldCompleted(t, ds, id)
	})

	t.Run("held restart stays queued", func(t *testing.T) {
		root := t.TempDir()
		workspaceDir := filepath.Join(root, "workspaces")
		require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
		flagPath := filepath.Join(root, "maintenance-hold")
		require.NoError(t, os.WriteFile(flagPath, []byte("held\n"), 0o600))
		writeMaintenanceHoldWorkflow(t, workspaceDir)
		configPath := maintenanceHoldConfig(t, root, workspaceDir, flagPath)

		first, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		settleRunnerInventoryForTest(t, first)
		first.disableAutomaticDiscovery()
		require.NoError(t, first.Start(ctx))
		id, started, err := first.eng.Trigger(adminCtxForLocalUser(t, first), "hold-wf", map[string]any{}, "normal")
		require.NoError(t, err)
		require.False(t, started)
		require.Equal(t, instance.StateQueued, maintenanceHoldRow(t, first, id).State)
		first.Close(context.Background())

		second, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		settleRunnerInventoryForTest(t, second)
		t.Cleanup(func() { second.Close(context.Background()) })
		second.disableAutomaticDiscovery()
		require.NoError(t, second.Start(ctx))
		require.Never(t, func() bool {
			inst, err := second.instanceRepo.Get(context.Background(), id)
			return err == nil && inst.State != instance.StateQueued
		}, 3*time.Second, 25*time.Millisecond, "a restart with the flag present must not admit the queued row")
		require.Equal(t, instance.StateQueued, maintenanceHoldRow(t, second, id).State)

		require.NoError(t, os.Remove(flagPath))
		requireMaintenanceHoldCompleted(t, second, id)
	})

	t.Run("clear restart drains", func(t *testing.T) {
		root := t.TempDir()
		workspaceDir := filepath.Join(root, "workspaces")
		require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
		flagPath := filepath.Join(root, "maintenance-hold")
		require.NoError(t, os.WriteFile(flagPath, []byte("held\n"), 0o600))
		writeMaintenanceHoldWorkflow(t, workspaceDir)
		configPath := maintenanceHoldConfig(t, root, workspaceDir, flagPath)

		first, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		settleRunnerInventoryForTest(t, first)
		first.disableAutomaticDiscovery()
		require.NoError(t, first.Start(ctx))
		id, started, err := first.eng.Trigger(adminCtxForLocalUser(t, first), "hold-wf", map[string]any{}, "normal")
		require.NoError(t, err)
		require.False(t, started)
		require.Equal(t, instance.StateQueued, maintenanceHoldRow(t, first, id).State)
		first.Close(context.Background())
		require.NoError(t, os.Remove(flagPath))

		second, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		settleRunnerInventoryForTest(t, second)
		t.Cleanup(func() { second.Close(context.Background()) })
		second.disableAutomaticDiscovery()
		require.NoError(t, second.Start(ctx))
		requireMaintenanceHoldCompleted(t, second, id)
	})

	t.Run("stat-error path fails closed then recovers", func(t *testing.T) {
		root := t.TempDir()
		workspaceDir := filepath.Join(root, "workspaces")
		require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
		// A path whose parent is a regular file makes Lstat fail with ENOTDIR,
		// which the adapter must treat as held rather than clear.
		parent := filepath.Join(root, "not-a-directory")
		require.NoError(t, os.WriteFile(parent, []byte("not a dir\n"), 0o600))
		flagPath := filepath.Join(parent, "maintenance-hold")
		writeMaintenanceHoldWorkflow(t, workspaceDir)
		configPath := maintenanceHoldConfig(t, root, workspaceDir, flagPath)

		ds, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		settleRunnerInventoryForTest(t, ds)
		t.Cleanup(func() { ds.Close(context.Background()) })
		ds.disableAutomaticDiscovery()
		require.NoError(t, ds.Start(ctx))

		id, started, err := ds.eng.Trigger(adminCtxForLocalUser(t, ds), "hold-wf", map[string]any{}, "normal")
		require.NoError(t, err)
		require.False(t, started)
		require.Equal(t, instance.StateQueued, maintenanceHoldRow(t, ds, id).State)
		require.Never(t, func() bool {
			inst, err := ds.instanceRepo.Get(context.Background(), id)
			return err == nil && inst.State != instance.StateQueued
		}, 3*time.Second, 25*time.Millisecond, "a stat error must fail closed and hold the row")

		// Removing the parent makes the flag path absent, not an error.
		require.NoError(t, os.Remove(parent))
		requireMaintenanceHoldCompleted(t, ds, id)
	})

	t.Run("no path completes as today", func(t *testing.T) {
		root := t.TempDir()
		workspaceDir := filepath.Join(root, "workspaces")
		require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
		writeMaintenanceHoldWorkflow(t, workspaceDir)
		configPath := maintenanceHoldConfig(t, root, workspaceDir, "")

		ds, err := initDomain(ctx, configPath)
		require.NoError(t, err)
		settleRunnerInventoryForTest(t, ds)
		t.Cleanup(func() { ds.Close(context.Background()) })
		ds.disableAutomaticDiscovery()
		require.NoError(t, ds.Start(ctx))

		id, started, err := ds.eng.Trigger(adminCtxForLocalUser(t, ds), "hold-wf", map[string]any{}, "normal")
		require.NoError(t, err)
		require.True(t, started, "an unset hold path must keep today's start behaviour")
		requireMaintenanceHoldCompleted(t, ds, id)
	})
}
