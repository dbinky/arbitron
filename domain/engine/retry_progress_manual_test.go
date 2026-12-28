package engine_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/variable"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestManualRetryNextAttemptIsPerInvocationSameSecond keeps the first visit's
// success and the next visit's creation/failure in one synctest second. Manual
// retries must number from each visit's own invocation journal, never a
// same-second node trace.
func TestManualRetryNextAttemptIsPerInvocationSameSecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		f := newTestFixtures()
		wf := &workflow.Workflow{
			Name: "manual-loop",
			Nodes: []workflow.Node{
				{ID: "A", Type: workflow.NodeTypeScript, Entrypoint: true},
				{ID: "B", Type: workflow.NodeTypeScript},
			},
			Edges: []workflow.Edge{
				{Source: "A", Target: "B"},
				{Source: "B", Target: "A", Output: "again"},
			},
		}
		f.workflowRepo.add(wf)
		invs := engine.NewMemoryInvocationStore()
		f.engine.SetInvocationStore(invs)
		store := newMemRetryStore(f.nodeExecRepo)
		f.engine.SetRetryProgressStore(store)

		var mu sync.Mutex
		var identities []engine.StepIdentity
		aCalls := 0
		f.executor.onNode("A", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
			sid, _ := engine.StepIdentityFromContext(ctx)
			mu.Lock()
			identities = append(identities, sid)
			aCalls++
			call := aCalls
			mu.Unlock()
			if call == 1 || call == 3 {
				return nil, errors.New("halt failure")
			}
			return &engine.NodeResult{Output: map[string]any{"ok": true}}, nil
		})
		bCalls := 0
		f.executor.onNode("B", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			bCalls++
			if bCalls == 1 {
				return &engine.NodeResult{OutputPort: "again"}, nil
			}
			return &engine.NodeResult{OutputPort: "done"}, nil
		})

		admin := adminCtx(uuid.New())
		id, _, err := f.engine.Trigger(admin, wf.Name, nil, "normal")
		require.NoError(t, err)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
		f.engine.Shutdown()

		inv1, err := invs.Begin(ctx, id, "A")
		require.NoError(t, err)
		p1, budget1, reopened1, err := store.LoadRetryState(ctx, inv1.ID)
		require.NoError(t, err)
		require.True(t, p1.Exhausted)
		assert.Equal(t, 1, p1.Attempt)
		assert.Nil(t, budget1)
		assert.Zero(t, reopened1)
		beforeFirstRetry := store.nextAttemptCallCount(inv1.ID)

		// Manual Retry of visit 1 succeeds at attempt 2, then B loops back to a
		// fresh visit of A which fails at attempt 1.
		require.NoError(t, f.engine.Retry(admin, id, nil))
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
		f.engine.Shutdown()

		mu.Lock()
		require.Len(t, identities, 3, "visit 1 attempt 2 and visit 2 attempt 1 must both execute")
		sid := append([]engine.StepIdentity(nil), identities...)
		mu.Unlock()
		assert.Equal(t, []int{1, 2, 1}, []int{sid[0].Attempt, sid[1].Attempt, sid[2].Attempt})
		assert.Equal(t, sid[0].InvocationID, sid[1].InvocationID, "both attempts of visit 1 share its invocation")
		assert.NotEqual(t, sid[0].InvocationID, sid[2].InvocationID, "visit 2 has its own invocation")
		assert.Equal(t, 1, sid[2].Attempt, "a new visit starts at attempt 1, never a trace-derived attempt 3")
		assert.Greater(t, store.nextAttemptCallCount(inv1.ID), beforeFirstRetry,
			"the first manual start reads its next attempt by visit ID")

		inv2, err := invs.Begin(ctx, id, "A")
		require.NoError(t, err)
		assert.Equal(t, sid[2].InvocationID, inv2.ID)
		p2, budget2, reopened2, err := store.LoadRetryState(ctx, inv2.ID)
		require.NoError(t, err)
		require.True(t, p2.Exhausted)
		assert.Equal(t, 1, p2.Attempt)
		assert.Nil(t, budget2)
		assert.Zero(t, reopened2)
		beforeSecondRetry := store.nextAttemptCallCount(inv2.ID)

		// Manual Retry of visit 2 succeeds at attempt 2 and exits through B.
		require.NoError(t, f.engine.Retry(admin, id, nil))
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
		f.engine.Shutdown()

		mu.Lock()
		require.Len(t, identities, 4)
		sid = append([]engine.StepIdentity(nil), identities...)
		mu.Unlock()
		assert.Equal(t, []int{1, 2, 1, 2}, []int{sid[0].Attempt, sid[1].Attempt, sid[2].Attempt, sid[3].Attempt})
		assert.Equal(t, sid[0].InvocationID, sid[1].InvocationID)
		assert.Equal(t, sid[2].InvocationID, sid[3].InvocationID)
		assert.NotEqual(t, sid[0].InvocationID, sid[2].InvocationID)
		assert.Greater(t, store.nextAttemptCallCount(inv2.ID), beforeSecondRetry,
			"the second manual start reads its next attempt by the second visit ID")

		// Same-second timestamps, including visit 2's creation.
		second := func(tm time.Time) time.Time { return tm.Truncate(time.Second) }
		execs, err := f.nodeExecRepo.ListByInstance(ctx, id)
		require.NoError(t, err)
		var aExecs []instance.NodeExecution
		for _, ex := range execs {
			if ex.NodeID == "A" {
				aExecs = append(aExecs, ex)
			}
		}
		require.Len(t, aExecs, 4)
		assert.Equal(t, instance.NodeStatusFailed, aExecs[0].Status)
		assert.Equal(t, 1, aExecs[0].Attempt)
		assert.Equal(t, instance.NodeStatusSucceeded, aExecs[1].Status)
		assert.Equal(t, 2, aExecs[1].Attempt)
		assert.Equal(t, instance.NodeStatusFailed, aExecs[2].Status)
		assert.Equal(t, 1, aExecs[2].Attempt)
		assert.Equal(t, instance.NodeStatusSucceeded, aExecs[3].Status)
		assert.Equal(t, 2, aExecs[3].Attempt)
		require.NotNil(t, aExecs[1].CompletedAt)
		visit1Success := *aExecs[1].CompletedAt
		visit2, err := invs.Get(ctx, inv2.ID)
		require.NoError(t, err)
		assert.True(t, second(visit1Success).Equal(second(visit2.CreatedAt)),
			"visit 1's success and visit 2's creation share the same second: %s vs %s", visit1Success, visit2.CreatedAt)
		for i := range aExecs {
			assert.True(t, second(aExecs[i].StartedAt).Equal(second(visit1Success)), "A execution %d shares the second", i)
			require.NotNil(t, aExecs[i].CompletedAt)
			assert.True(t, second(*aExecs[i].CompletedAt).Equal(second(visit1Success)), "A execution %d completion shares the second", i)
		}

		// Separate journal positions, one per visit.
		final1, budget1, reopened1, err := store.LoadRetryState(ctx, inv1.ID)
		require.NoError(t, err)
		final2, budget2, reopened2, err := store.LoadRetryState(ctx, inv2.ID)
		require.NoError(t, err)
		assert.Equal(t, 2, final1.Attempt)
		assert.Equal(t, 2, final2.Attempt)
		assert.False(t, final1.Exhausted)
		assert.False(t, final2.Exhausted)
		require.NotNil(t, final1.LastExecution)
		require.NotNil(t, final2.LastExecution)
		assert.NotEqual(t, final1.LastExecution.ID, final2.LastExecution.ID, "failure journal positions stay partition by invocation")
		require.NotNil(t, budget1)
		require.NotNil(t, budget2)
		assert.Equal(t, 2, *budget1)
		assert.Equal(t, 2, *budget2)
		assert.Equal(t, 1, reopened1)
		assert.Equal(t, 1, reopened2)
	})
}

func TestManualRetryGrantSurvivesTransitionFailure(t *testing.T) {
	ctx := context.Background()
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)
	invs := engine.NewMemoryInvocationStore()
	f.engine.SetInvocationStore(invs)
	store := newMemRetryStore(f.nodeExecRepo)
	f.engine.SetRetryProgressStore(store)
	f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
		return nil, errors.New("first execution failed")
	})
	admin := adminCtx(uuid.New())
	id, _, err := f.engine.Trigger(admin, wf.Name, nil, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
	f.engine.Shutdown()

	inv, err := invs.Begin(ctx, id, "A")
	require.NoError(t, err)
	p, budget, reopened, err := store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	require.True(t, p.Exhausted)
	require.Equal(t, 1, p.Attempt)
	require.Nil(t, budget)
	require.Zero(t, reopened)

	// A live manifest edit after the failure must not change the captured
	// halt policy used to size the manual grant.
	edited := singleNodeWorkflow()
	edited.Nodes[0].ErrorBehavior = workflow.ErrorBehavior{Type: "retry", Retries: 5, RetryDelaySeconds: 1}
	f.workflowRepo.add(edited)

	boom := errors.New("running transition write failed")
	f.instanceRepo.mu.Lock()
	f.instanceRepo.updateStateErr = boom
	f.instanceRepo.mu.Unlock()

	err = f.engine.Retry(admin, id, nil)
	require.ErrorIs(t, err, boom)
	stored, gerr := f.instanceRepo.Get(ctx, id)
	require.NoError(t, gerr)
	assert.Equal(t, instance.StateFailed, stored.State, "a failed running write leaves a retryable failed row")
	assert.Empty(t, f.engine.Walkers(), "no walker is registered on a failed transition")
	assert.Len(t, f.executor.getCalls(), 1, "no new execution is launched")
	execs, lerr := f.nodeExecRepo.ListByInstance(ctx, id)
	require.NoError(t, lerr)
	assert.Len(t, execs, 1)

	live, liveBudget, liveReopened, err := store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, live.Attempt, "the durable grant advanced the same visit")
	assert.False(t, live.Exhausted)
	require.NotNil(t, liveBudget, "the grant is live despite the failed state write")
	assert.Equal(t, 2, *liveBudget, "the captured halt policy grants one attempt, not the live retry policy")
	assert.Equal(t, 1, liveReopened, "exactly one durable reopen")
	assert.Nil(t, live.RetryNotBefore)

	f.instanceRepo.mu.Lock()
	f.instanceRepo.updateStateErr = nil
	f.instanceRepo.mu.Unlock()

	var mu sync.Mutex
	var seen []engine.StepIdentity
	exec2 := newMockExecutor()
	exec2.onNode("A", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
		sid, _ := engine.StepIdentityFromContext(ctx)
		mu.Lock()
		seen = append(seen, sid)
		mu.Unlock()
		return &engine.NodeResult{Output: map[string]any{"result": "ok"}}, nil
	})
	eng2 := restartedEngine(f, map[workflow.NodeType]engine.NodeExecutor{workflow.NodeTypeScript: exec2}, invs)
	eng2.SetRetryProgressStore(store)
	require.NoError(t, eng2.Retry(admin, id, nil))
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	eng2.Shutdown()

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, 1, "exactly one further attempt executes")
	assert.Equal(t, 2, seen[0].Attempt)
	assert.Equal(t, inv.ID, seen[0].InvocationID)
	require.Len(t, exec2.getCalls(), 1)

	final, finalBudget, finalReopened, err := store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, final.Attempt)
	assert.Equal(t, 2, *finalBudget, "the captured policy's persisted grant remains authoritative")
	assert.Equal(t, 1, finalReopened, "the resumed live grant is not reopened again")
}

func TestManualRetryReopenFailureLeavesRunFailed(t *testing.T) {
	runErrorCase := func(t *testing.T, inject func(*memRetryStore, error)) {
		t.Helper()
		ctx := context.Background()
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		f.workflowRepo.add(wf)
		invs := engine.NewMemoryInvocationStore()
		f.engine.SetInvocationStore(invs)
		store := newMemRetryStore(f.nodeExecRepo)
		f.engine.SetRetryProgressStore(store)
		var callMu sync.Mutex
		calls := 0
		f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			callMu.Lock()
			calls++
			call := calls
			callMu.Unlock()
			if call == 1 {
				return nil, errors.New("first execution failed")
			}
			return &engine.NodeResult{Output: map[string]any{"result": "ok"}}, nil
		})
		admin := adminCtx(uuid.New())
		id, _, err := f.engine.Trigger(admin, wf.Name, nil, "normal")
		require.NoError(t, err)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
		f.engine.Shutdown()
		inv, err := invs.Begin(ctx, id, "A")
		require.NoError(t, err)
		before, beforeBudget, beforeReopened, err := store.LoadRetryState(ctx, inv.ID)
		require.NoError(t, err)
		require.True(t, before.Exhausted)

		boom := errors.New("injected retry journal failure")
		inject(store, boom)
		err = f.engine.Retry(admin, id, nil)
		require.ErrorIs(t, err, boom)

		stored, gerr := f.instanceRepo.Get(ctx, id)
		require.NoError(t, gerr)
		assert.Equal(t, instance.StateFailed, stored.State)
		assert.Empty(t, f.eventBus.eventsOfType(id, "instance.retrying"), "no retrying event is published")
		assert.Empty(t, f.engine.Walkers(), "no walker is registered")
		assert.Len(t, f.executor.getCalls(), 1, "no execution is launched")
		execs, lerr := f.nodeExecRepo.ListByInstance(ctx, id)
		require.NoError(t, lerr)
		assert.Len(t, execs, 1)

		inject(store, nil)
		after, afterBudget, afterReopened, err := store.LoadRetryState(ctx, inv.ID)
		require.NoError(t, err)
		assert.Equal(t, before, after, "the exhausted journal is exactly unchanged")
		assert.Equal(t, beforeBudget, afterBudget)
		assert.Equal(t, beforeReopened, afterReopened)

		require.NoError(t, f.engine.Retry(admin, id, nil))
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
		f.engine.Shutdown()
		final, finalBudget, finalReopened, err := store.LoadRetryState(ctx, inv.ID)
		require.NoError(t, err)
		assert.Equal(t, 2, final.Attempt)
		require.NotNil(t, finalBudget)
		assert.Equal(t, 2, *finalBudget)
		assert.Equal(t, 1, finalReopened)
	}

	t.Run("load error", func(t *testing.T) {
		runErrorCase(t, func(s *memRetryStore, err error) { s.setLoadStateErr(err) })
	})
	t.Run("reopen error", func(t *testing.T) {
		runErrorCase(t, func(s *memRetryStore, err error) { s.setReopenErr(err) })
	})

	t.Run("held and unauthorized refusals grant nothing", func(t *testing.T) {
		ctx := context.Background()
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		f.workflowRepo.add(wf)
		invs := engine.NewMemoryInvocationStore()
		f.engine.SetInvocationStore(invs)
		store := newMemRetryStore(f.nodeExecRepo)
		f.engine.SetRetryProgressStore(store)
		f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			return nil, errors.New("first execution failed")
		})
		owner := uuid.New()
		admin := adminCtx(owner)
		id, _, err := f.engine.Trigger(admin, wf.Name, nil, "normal")
		require.NoError(t, err)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
		f.engine.Shutdown()
		inv, err := invs.Begin(ctx, id, "A")
		require.NoError(t, err)
		before, beforeBudget, beforeReopened, err := store.LoadRetryState(ctx, inv.ID)
		require.NoError(t, err)

		hold := &scriptedHold{fallback: true}
		f.engine.SetMaintenanceHold(hold)
		err = f.engine.Retry(admin, id, nil)
		require.ErrorIs(t, err, engine.ErrMaintenanceHold)
		hold.setHeld(false)
		err = f.engine.Retry(userCtx(uuid.New()), id, nil)
		require.Error(t, err)
		require.NotErrorIs(t, err, engine.ErrMaintenanceHold)

		after, afterBudget, afterReopened, err := store.LoadRetryState(ctx, inv.ID)
		require.NoError(t, err)
		assert.Equal(t, before, after)
		assert.Equal(t, beforeBudget, afterBudget)
		assert.Equal(t, beforeReopened, afterReopened)
		stored, gerr := f.instanceRepo.Get(ctx, id)
		require.NoError(t, gerr)
		assert.Equal(t, instance.StateFailed, stored.State)
		assert.Empty(t, f.engine.Walkers())
		assert.Len(t, f.executor.getCalls(), 1)
		assert.Empty(t, f.eventBus.eventsOfType(id, "instance.retrying"))
	})

	t.Run("two concurrent retries grant once and reject the stale caller", func(t *testing.T) {
		ctx := context.Background()
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		f.workflowRepo.add(wf)
		invs := engine.NewMemoryInvocationStore()
		f.engine.SetInvocationStore(invs)
		store := newMemRetryStore(f.nodeExecRepo)
		f.engine.SetRetryProgressStore(store)

		started := make(chan struct{})
		release := make(chan struct{})
		var startedOnce sync.Once
		var callMu sync.Mutex
		calls := 0
		f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			callMu.Lock()
			calls++
			call := calls
			callMu.Unlock()
			if call == 1 {
				return nil, errors.New("first execution failed")
			}
			startedOnce.Do(func() { close(started) })
			<-release
			return &engine.NodeResult{Output: map[string]any{"result": "ok"}}, nil
		})
		admin := adminCtx(uuid.New())
		id, _, err := f.engine.Trigger(admin, wf.Name, nil, "normal")
		require.NoError(t, err)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
		f.engine.Shutdown()
		t.Cleanup(func() {
			select {
			case <-release:
			default:
				close(release)
			}
		})
		inv, err := invs.Begin(ctx, id, "A")
		require.NoError(t, err)

		// Hold both authorization reads until each caller has captured the
		// failed row, then let them race into the transition's fresh re-read.
		// Removing that fresh-state check must let the stale caller proceed.
		bothAuth := make(chan struct{})
		var authOnce sync.Once
		var getMu sync.Mutex
		authGets := 0
		f.instanceRepo.afterGet = func(got uuid.UUID) {
			if got != id {
				return
			}
			getMu.Lock()
			authGets++
			n := authGets
			getMu.Unlock()
			if n == 2 {
				authOnce.Do(func() { close(bothAuth) })
			}
			if n <= 2 {
				<-bothAuth
			}
		}

		errs := make(chan error, 2)
		for i := 0; i < 2; i++ {
			go func() { errs <- f.engine.Retry(admin, id, nil) }()
		}
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("the accepted retry never started its held execution")
		}
		var got []error
		for i := 0; i < 2; i++ {
			select {
			case e := <-errs:
				got = append(got, e)
			case <-time.After(5 * time.Second):
				t.Fatal("both concurrent Retry calls did not return")
			}
		}
		var successes, notFailed int
		for _, e := range got {
			if e == nil {
				successes++
			} else if errors.Is(e, instance.ErrNotFailed) {
				notFailed++
			} else {
				t.Fatalf("unexpected concurrent Retry error: %v", e)
			}
		}
		assert.Equal(t, 1, successes, "exactly one concurrent Retry is accepted")
		assert.Equal(t, 1, notFailed, "the stale caller is refused for the now-running state")

		live, budget, reopened, err := store.LoadRetryState(ctx, inv.ID)
		require.NoError(t, err)
		assert.Equal(t, 2, live.Attempt)
		assert.False(t, live.Exhausted)
		require.NotNil(t, budget)
		assert.Equal(t, 2, *budget, "exactly one reopen grant")
		assert.Equal(t, 1, reopened)
		assert.Len(t, f.engine.Walkers(), 1, "one executing walker")
		assert.Len(t, f.eventBus.eventsOfType(id, "instance.retrying"), 1)
		callMu.Lock()
		assert.Equal(t, 2, calls, "only the accepted walker executes attempt 2")
		callMu.Unlock()

		close(release)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
		f.engine.Shutdown()
		callMu.Lock()
		assert.Equal(t, 2, calls)
		callMu.Unlock()
		_, finalBudget, finalReopened, err := store.LoadRetryState(ctx, inv.ID)
		require.NoError(t, err)
		assert.Equal(t, 2, *finalBudget)
		assert.Equal(t, 1, finalReopened)
	})
}
