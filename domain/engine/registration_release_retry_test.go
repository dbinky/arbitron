package engine_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/variable"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEngineRegistrationWaitReleasePreservesRetryPosition drives a second
// attempt after a persisted retry failure, then releases that attempt. The
// release must leave the instance running with its open invocation and the
// already-persisted retry position intact: no new execution row, no failure
// journal entry and no capacity-freed notification.
func TestEngineRegistrationWaitReleasePreservesRetryPosition(t *testing.T) {
	ctx := context.Background()
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	wf.Nodes[0].ErrorBehavior = workflow.ErrorBehavior{Type: "retry", Retries: 1}
	f.workflowRepo.add(wf)
	invs := engine.NewMemoryInvocationStore()
	f.engine.SetInvocationStore(invs)
	store := newMemRetryStore(f.nodeExecRepo)
	f.engine.SetRetryProgressStore(store)
	t.Cleanup(f.engine.Shutdown)

	released := fmt.Errorf("shutdown released registration: %w", engine.ErrRegistrationWaitReleased)
	var mu sync.Mutex
	var seen []engine.StepIdentity
	f.executor.onNode("A", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
		sid, _ := engine.StepIdentityFromContext(ctx)
		mu.Lock()
		seen = append(seen, sid)
		call := len(seen)
		mu.Unlock()
		if call == 1 {
			return nil, errors.New("provider 500")
		}
		return nil, released
	})

	notifiesBefore := f.queueManager.notifyCount()
	id, _, err := f.engine.Trigger(ctx, "single-wf", nil, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		mu.Lock()
		n := len(seen)
		mu.Unlock()
		return n == 2 && len(f.engine.Walkers()) == 0
	}, 5*time.Second, 10*time.Millisecond, "the walker must stop after the release sentinel")
	f.engine.Shutdown()

	mu.Lock()
	got := append([]engine.StepIdentity(nil), seen...)
	mu.Unlock()
	require.Len(t, got, 2, "attempt 1 fails normally and attempt 2 is released")
	assert.Equal(t, []int{1, 2}, []int{got[0].Attempt, got[1].Attempt})
	assert.Equal(t, got[0].InvocationID, got[1].InvocationID, "both attempts belong to the same node visit")

	inst, err := f.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateRunning, inst.State, "release leaves the run running for restart recovery")
	require.NotNil(t, inst.CurrentNodeID)
	assert.Equal(t, "A", *inst.CurrentNodeID)
	assert.Nil(t, inst.FailedNodeID)
	assert.Empty(t, f.eventBus.eventsOfType(id, engine.EventTypeNodeFailed))
	assert.Empty(t, f.eventBus.eventsOfType(id, engine.EventTypeInstanceFailed))
	assert.Empty(t, f.eventBus.eventsOfType(id, engine.EventTypeInstanceCompleted))
	assert.Empty(t, f.eventBus.eventsOfType(id, engine.EventTypeInstanceCancelled))

	inv, err := invs.Get(ctx, got[0].InvocationID)
	require.NoError(t, err)
	assert.Nil(t, inv.CommittedAt, "the released visit stays open")
	reopenedInv, err := invs.Begin(ctx, id, "A")
	require.NoError(t, err)
	assert.Equal(t, inv.ID, reopenedInv.ID, "restart reuses the open invocation")

	execs, err := f.nodeExecRepo.ListByInstance(ctx, id)
	require.NoError(t, err)
	require.Len(t, execs, 1, "only the ordinary attempt-1 failure is persisted")
	assert.Equal(t, 1, execs[0].Attempt)
	assert.Equal(t, instance.NodeStatusFailed, execs[0].Status)

	progress, budget, _, err := store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, progress.Attempt, "the previously persisted retry position survives release")
	assert.False(t, progress.Exhausted)
	require.NotNil(t, progress.RetryNotBefore)
	require.NotNil(t, progress.LastExecution)
	assert.Equal(t, execs[0].ID, progress.LastExecution.ID, "the prior failed execution remains the last journaled one")
	assert.Nil(t, budget)
	next, err := store.NextRetryAttempt(ctx, inv.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, next)
	assert.Equal(t, notifiesBefore, f.queueManager.notifyCount(), "the persisted running admission is not freed")
}
