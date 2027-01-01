package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRetryAfterRestartReopenFailureRoot drives the real composition root: a
// failing durable reopen leaves the exhausted run failed and untouched, and a
// later manual Retry after the store recovers reruns the node exactly once.
func TestRetryAfterRestartReopenFailureRoot(t *testing.T) {
	pinSinkRootEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	writeRetryAfterRestartWorkflow(t, workspaceDir)
	configPath := retryRootConfig(t, root, workspaceDir)
	counter := filepath.Join(t.TempDir(), "counter")

	ds, err := initDomain(ctx, configPath)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	seedBuiltStack(t, ds)
	// Assembly-only root: admit it and settle first registration, as serve's
	// onReady does; without it every dispatch waits on registration.
	settleRunnerInventoryForTest(t, ds)
	id, _, err := ds.eng.Trigger(adminCtxForLocalUser(t, ds), "retry-after-restart", map[string]any{"counter": counter}, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		inst, err := ds.instanceRepo.Get(ctx, id)
		return err == nil && inst.State == instance.StateFailed
	}, 30*time.Second, 25*time.Millisecond, "the first script failure must fail the run")
	ds.eng.Shutdown()

	inv := openInvocationFor(t, ds, id, "work")
	beforeProgress, beforeBudget, beforeReopened, err := ds.mobility.Commits.LoadRetryState(ctx, inv)
	require.NoError(t, err)
	require.True(t, beforeProgress.Exhausted)
	assert.Equal(t, 1, beforeProgress.Attempt)
	assert.Nil(t, beforeBudget)
	assert.Zero(t, beforeReopened)
	assert.Equal(t, 1, retryRootCounterLines(t, counter))
	ds.Close(ctx)

	reopenedStack, err := initDomain(ctx, configPath)
	require.NoError(t, err)
	t.Cleanup(func() { reopenedStack.Close(context.Background()) })
	seedBuiltStack(t, reopenedStack)
	// Assembly-only root: admit it and settle first registration, as serve's
	// onReady does; without it every dispatch waits on registration.
	settleRunnerInventoryForTest(t, reopenedStack)

	_, err = reopenedStack.db.Exec(`CREATE TRIGGER refuse_retry_reopen BEFORE UPDATE ON node_retry_progress
		BEGIN SELECT RAISE(ABORT,'injected reopen failure'); END`)
	require.NoError(t, err)

	err = reopenedStack.eng.Retry(adminCtxForLocalUser(t, reopenedStack), id, nil)
	require.Error(t, err)
	assert.ErrorContains(t, err, "failed to reopen retry budget on retry")
	assert.ErrorContains(t, err, "injected reopen failure")

	stored, err := reopenedStack.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateFailed, stored.State, "a failed reopen leaves the run retryable and failed")
	assert.Empty(t, reopenedStack.eng.Walkers(), "no walker is registered after a failed reopen")
	assert.Equal(t, 1, retryRootCounterLines(t, counter), "no native rerun happens after a failed reopen")
	trace, err := reopenedStack.eng.GetTrace(adminCtxForLocalUser(t, reopenedStack), id)
	require.NoError(t, err)
	assert.Len(t, trace, 1, "no new execution is recorded")
	jobs, err := reopenedStack.runners.ledger.ListByRun(ctx, id)
	require.NoError(t, err)
	assert.Len(t, jobs, 1, "no new job is created")

	afterProgress, afterBudget, afterReopened, err := reopenedStack.mobility.Commits.LoadRetryState(ctx, inv)
	require.NoError(t, err)
	assert.Equal(t, beforeProgress, afterProgress)
	assert.Equal(t, beforeBudget, afterBudget)
	assert.Equal(t, beforeReopened, afterReopened)

	_, err = reopenedStack.db.Exec(`DROP TRIGGER refuse_retry_reopen`)
	require.NoError(t, err)
	require.NoError(t, reopenedStack.eng.Retry(adminCtxForLocalUser(t, reopenedStack), id, nil))
	require.Eventually(t, func() bool {
		inst, err := reopenedStack.instanceRepo.Get(ctx, id)
		return err == nil && inst.State.IsTerminal()
	}, 30*time.Second, 25*time.Millisecond, "the recovered manual retry must reach a terminal state")
	reopenedStack.eng.Shutdown()

	final, err := reopenedStack.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateCompleted, final.State)
	assert.Equal(t, 2, retryRootCounterLines(t, counter), "the recovered retry reruns the node once")
	finalProgress, finalBudget, finalReopened, err := reopenedStack.mobility.Commits.LoadRetryState(ctx, inv)
	require.NoError(t, err)
	assert.Equal(t, 2, finalProgress.Attempt)
	assert.False(t, finalProgress.Exhausted)
	require.NotNil(t, finalBudget)
	assert.Equal(t, 2, *finalBudget)
	assert.Equal(t, 1, finalReopened)
}
