package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// isolatedMarker tells a re-executed test binary that its environment was
// already cleaned, so what a test sets for it stays. It must not start with
// ARBITRON_, which the config loader reads.
const isolatedMarker = "ARB_TEST_ENV_ISOLATED"

// inheritedOverrides outrank every test's config file and could point a booted
// stack, which deletes workspaces, at a real deployment or a live channel.
var inheritedOverrides = []string{
	"ARBITRON_DATABASE_PATH",
	"ARBITRON_WORKSPACE_PATH",
	"ARBITRON_WORKSPACE_RETENTIONDAYS",
	"ARBITRON_NOTIFICATIONS_TEAMS_ENABLED",
	"ARBITRON_NOTIFICATIONS_TEAMS_WEBHOOKURL",
}

// isolateInheritedEnv removes the developer's overrides from this test process
// and everything it starts. TestMain calls it before any test.
func isolateInheritedEnv() {
	if os.Getenv(isolatedMarker) != "" {
		return
	}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		for _, override := range inheritedOverrides {
			// The loader lower-cases names, so any spelling counts.
			if strings.EqualFold(name, override) {
				os.Unsetenv(name)
			}
		}
	}
	os.Setenv(isolatedMarker, "1")
}

// requireTemporaryRoots refuses to start a sweeping stack whose database or
// workspace is outside the temporary folder.
func requireTemporaryRoots(databasePath, workspacePath string) error {
	for _, path := range []string{databasePath, workspacePath} {
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(filepath.Clean(os.TempDir()), abs)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			return fmt.Errorf("test stack would sweep outside the temporary folder: %s", path)
		}
	}
	return nil
}

func TestTestIsolation_RefusesToSweepOutsideTemporaryFolders(t *testing.T) {
	h := newWorkspaceExpiryHost(t, "")
	for name, spoil := range map[string]func(*domainStack){
		"workspace": func(ds *domainStack) { ds.cfg.Workspace.Path = "/var/lib/arbitron/workspaces" },
		"database":  func(ds *domainStack) { ds.cfg.Database.Path = "/var/lib/arbitron/arbitron.db" },
	} {
		t.Run(name, func(t *testing.T) {
			ds := h.build(t, offlineModelDependencies())
			spoil(ds)
			require.ErrorContains(t, ds.Start(context.Background()), "outside the temporary folder")
		})
	}
}

// A developer's shell points at a deployment with an old workspace and at a
// live Teams channel. Stacks that sweep, run in a fresh test binary under that
// environment, leave all of it alone.
func TestTestIsolation_HostileInheritedOverrides(t *testing.T) {
	var posts atomic.Int32
	webhook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { posts.Add(1) }))
	t.Cleanup(webhook.Close)

	deployment := t.TempDir()
	database := filepath.Join(deployment, "arbitron.db")
	instances := filepath.Join(deployment, "workspaces", "instances")
	sentinel := filepath.Join(instances, uuid.NewString(), "sentinel.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(sentinel), 0o700))
	require.NoError(t, os.WriteFile(sentinel, []byte("keep"), 0o600))

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.count=1", "-test.v", "-test.run",
		"^(TestWorkspaceExpiry_AnnouncesThenDeletesAfterTheWait|TestWorkspaceExpiry_ZeroRetentionKeepsTheWorkspace|TestMaintenanceHold_EngineRefusesAndReports_Root)$")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, isolatedMarker+"=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env,
		"ARBITRON_DATABASE_PATH="+database,
		"ARBITRON_WORKSPACE_PATH="+filepath.Join(deployment, "workspaces"),
		"ARBITRON_WORKSPACE_RETENTIONDAYS=365",
		"ARBITRON_NOTIFICATIONS_TEAMS_ENABLED=true",
		"ARBITRON_NOTIFICATIONS_TEAMS_WEBHOOKURL="+webhook.URL,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Contains(t, string(out), "--- PASS: TestWorkspaceExpiry_AnnouncesThenDeletesAfterTheWait")

	assert.NoFileExists(t, database)
	assert.FileExists(t, sentinel)
	entries, err := os.ReadDir(instances)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	assert.Zero(t, posts.Load())
}
