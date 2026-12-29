package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	runnerinventory "github.com/arbitron/arbitron/adapter/runner/inventory"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuiltinSourceSync_DetectFailureRetainsPartialInventoryAndSanitizesLog(t *testing.T) {
	ctx := context.Background()
	reg := rsRegistry(t)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	const marker = "detect-dependency-marker"
	sync := newBuiltinSourceSync(builtinSourceSyncDeps{
		Registry:      reg,
		Inventory:     runnerinventory.Config{Connections: rsConns{conns: []provider.Connection{{Name: "acme", Provider: "openrouter"}}}},
		StepLimit:     8,
		RunnerVersion: "1.2.3",
		WorkspaceRoot: "/srv/ws",
		Logger:        logger,
		Clock:         func() time.Time { return time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC) },
		Detect: func(ctx context.Context, cfg runnerinventory.Config) (runner.InventoryInput, error) {
			conns, _ := cfg.Connections.List(ctx)
			return runner.InventoryInput{
				ClaudeCLI:   &runner.HarnessPresence{Path: "/opt/claude", Version: "2.1.330", Supported: true},
				Connections: conns,
			}, errors.New(marker)
		},
	})
	require.NoError(t, sync.Sync(ctx))
	rn, _, err := reg.GetRunner(ctx, runner.BuiltInRunnerID)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"claude-code": "2.1.330"}, rn.HarnessVersions, "partial harness facts survive the fallback")
	ids := rsSourceIDs(t, reg)
	assert.Contains(t, ids, runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredServerConnection, "acme"))
	assert.NotContains(t, logs.String(), marker, "detection failure logging never includes the external error chain")
}

func TestBuiltinSourceSync_ConnectionListFailureStatusAndLogStaySafe(t *testing.T) {
	ctx := context.Background()
	reg := rsRegistry(t)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	const detectMarker = "detect-dependency-marker"
	const listMarker = "list-dependency-marker"
	sync := newBuiltinSourceSync(builtinSourceSyncDeps{
		Registry:  reg,
		Inventory: runnerinventory.Config{Connections: rsConns{err: errors.New(listMarker)}},
		StepLimit: 8, Logger: logger,
		Detect: func(context.Context, runnerinventory.Config) (runner.InventoryInput, error) {
			return runner.InventoryInput{}, errors.New(detectMarker)
		},
	})
	regCoord := newRunnerRegistration(sync.Sync, nil)
	err := regCoord.syncOnce(ctx)
	require.Error(t, err)
	assert.ErrorContains(t, err, listMarker, "the saved-write error chain is preserved for the caller")
	status := regCoord.Status()
	assert.Equal(t, runner.RegistrationFailing, status.State)
	assert.Equal(t, "could not list saved connections", status.LastError)
	assert.NotContains(t, status.LastError, listMarker)
	assert.NotContains(t, status.LastError, detectMarker)
	assert.NotContains(t, logs.String(), detectMarker)
	assert.NotContains(t, logs.String(), listMarker)
}

func TestSyncingConnStore_ResyncUsesNonCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	inner := &rsStore{}
	var syncErr error
	store := newSyncingConnStore(inner, func(syncCtx context.Context) error {
		syncErr = syncCtx.Err()
		return syncErr
	})
	require.NoError(t, store.Delete(ctx, "a"), "a caller cancellation after commit must not skip the resync")
	assert.NoError(t, syncErr)
	assert.Equal(t, []string{"delete a"}, inner.writes)
}
