package engine_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/variable"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hardeningRetryStore embeds a real RetryProgressStore and injects failures or
// inconsistent results into individual calls.
type hardeningRetryStore struct {
	engine.RetryProgressStore

	mu             sync.Mutex
	loadErr        error
	loadStateFn    func(context.Context, uuid.UUID) (engine.RetryProgress, *int, int, error)
	nextErr        error
	nextErrAt      int
	nextCalls      int
	nextOverride   *int
	nextOverrideAt int
	commitErr      error
	commitResult   func(engine.RetryProgress, *time.Time) engine.RetryProgress
}

func (s *hardeningRetryStore) LoadRetryState(ctx context.Context, inv uuid.UUID) (engine.RetryProgress, *int, int, error) {
	s.mu.Lock()
	err := s.loadErr
	fn := s.loadStateFn
	s.mu.Unlock()
	if err != nil {
		return engine.RetryProgress{}, nil, 0, err
	}
	if fn != nil {
		return fn(ctx, inv)
	}
	return s.RetryProgressStore.LoadRetryState(ctx, inv)
}

func (s *hardeningRetryStore) NextRetryAttempt(ctx context.Context, inv uuid.UUID) (int, error) {
	s.mu.Lock()
	s.nextCalls++
	call := s.nextCalls
	err, errAt := s.nextErr, s.nextErrAt
	override, overrideAt := s.nextOverride, s.nextOverrideAt
	s.mu.Unlock()
	if err != nil && (errAt == 0 || call == errAt) {
		return 0, err
	}
	if override != nil && (overrideAt == 0 || call == overrideAt) {
		return *override, nil
	}
	return s.RetryProgressStore.NextRetryAttempt(ctx, inv)
}

func (s *hardeningRetryStore) CommitRetryFailure(ctx context.Context, inv uuid.UUID, attempt int, x *instance.NodeExecution, at *time.Time) (engine.RetryProgress, error) {
	s.mu.Lock()
	err := s.commitErr
	transform := s.commitResult
	s.mu.Unlock()
	if err != nil {
		return engine.RetryProgress{}, err
	}
	p, cerr := s.RetryProgressStore.CommitRetryFailure(ctx, inv, attempt, x, at)
	if cerr != nil {
		return p, cerr
	}
	if transform != nil {
		p = transform(p, at)
	}
	return p, nil
}

// A live retry result that claims attempt 2 is eligible without a persisted
// deadline is inconsistent: the engine must fail the step as persistence
// instead of dispatching attempt 2 with a freshly computed delay.
func TestEngine_CommitRetryFailureMissingDeadlineIsPersistenceError(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	wf.Nodes[0].ErrorBehavior = workflow.ErrorBehavior{Type: "retry", Retries: 1}
	f.workflowRepo.add(wf)
	invs := engine.NewMemoryInvocationStore()
	f.engine.SetInvocationStore(invs)
	store := &hardeningRetryStore{RetryProgressStore: newMemRetryStore(f.nodeExecRepo)}
	store.commitResult = func(p engine.RetryProgress, at *time.Time) engine.RetryProgress {
		if at != nil {
			p.RetryNotBefore = nil
		}
		return p
	}
	f.engine.SetRetryProgressStore(store)
	f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
		return nil, errors.New("provider failed")
	})

	id, _, err := f.engine.Trigger(context.Background(), wf.Name, nil, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
	f.engine.Shutdown()

	assert.Len(t, f.executor.getCalls(), 1, "attempt 2 must not dispatch without a persisted deadline")
	evs := f.eventBus.eventsOfType(id, engine.EventTypeNodeFailed)
	require.Len(t, evs, 1)
	msg, _ := evs[0].Data.(map[string]any)["error"].(string)
	assert.Contains(t, msg, engine.ErrStepPersistence.Error())
}

// hardeningInvocationStore wraps the in-memory invocation store so a test can
// inject a Begin failure or count how many visits were manufactured.
type hardeningInvocationStore struct {
	engine.InvocationStore

	mu         sync.Mutex
	beginErr   error
	beginCalls int
}

func (s *hardeningInvocationStore) Begin(ctx context.Context, runID uuid.UUID, nodeID string) (engine.Invocation, error) {
	s.mu.Lock()
	s.beginCalls++
	err := s.beginErr
	s.mu.Unlock()
	if err != nil {
		return engine.Invocation{}, err
	}
	return s.InvocationStore.Begin(ctx, runID, nodeID)
}

func (s *hardeningInvocationStore) setBeginErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beginErr = err
}

func (s *hardeningInvocationStore) beginCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.beginCalls
}

func assertStepPersistenceEvent(t *testing.T, f *testFixtures, id uuid.UUID, want ...string) {
	t.Helper()
	evs := f.eventBus.eventsOfType(id, engine.EventTypeNodeFailed)
	require.Len(t, evs, 1)
	msg, _ := evs[0].Data.(map[string]any)["error"].(string)
	assert.Contains(t, msg, engine.ErrStepPersistence.Error())
	for _, w := range want {
		assert.Contains(t, msg, w)
	}
}

func TestManualRetryBeginFailureLeavesRunFailedAndJournalUnchanged(t *testing.T) {
	ctx := context.Background()
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)
	invs := &hardeningInvocationStore{InvocationStore: engine.NewMemoryInvocationStore()}
	f.engine.SetInvocationStore(invs)
	store := newMemRetryStore(f.nodeExecRepo)
	f.engine.SetRetryProgressStore(store)
	calls := 0
	f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
		calls++
		if calls == 1 {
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
	beforeBegins := invs.beginCount()

	boom := errors.New("invocation store offline")
	invs.setBeginErr(boom)
	err = f.engine.Retry(admin, id, nil)
	require.ErrorIs(t, err, boom)
	assert.ErrorContains(t, err, "failed to begin invocation on retry")

	stored, gerr := f.instanceRepo.Get(ctx, id)
	require.NoError(t, gerr)
	assert.Equal(t, instance.StateFailed, stored.State)
	assert.Empty(t, f.eventBus.eventsOfType(id, "instance.retrying"))
	assert.Empty(t, f.engine.Walkers())
	assert.Len(t, f.executor.getCalls(), 1)
	assert.Equal(t, beforeBegins+1, invs.beginCount(), "Retry attempted exactly one visit lookup")

	after, afterBudget, afterReopened, err := store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	assert.Equal(t, before, after, "the exhausted journal is unchanged")
	assert.Equal(t, beforeBudget, afterBudget)
	assert.Equal(t, beforeReopened, afterReopened)

	invs.setBeginErr(nil)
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

func TestManualRetryUnresolvableNodeDoesNotManufactureInvocation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*testFixtures, *workflow.Workflow, uuid.UUID)
	}{
		{
			name: "failed node missing from snapshot",
			mutate: func(f *testFixtures, _ *workflow.Workflow, id uuid.UUID) {
				ghost := "ghost"
				f.instanceRepo.mu.Lock()
				inst := f.instanceRepo.instances[id]
				inst.FailedNodeID = &ghost
				inst.CurrentNodeID = &ghost
				f.instanceRepo.mu.Unlock()
			},
		},
		{
			name: "snapshot cannot be parsed",
			mutate: func(f *testFixtures, _ *workflow.Workflow, id uuid.UUID) {
				f.instanceRepo.mu.Lock()
				f.instanceRepo.instances[id].WorkflowSnapshot = map[string]any{"nodes": make(chan int)}
				f.instanceRepo.mu.Unlock()
			},
		},
		{
			name: "no failed node current node or entrypoint",
			mutate: func(f *testFixtures, wf *workflow.Workflow, id uuid.UUID) {
				wf.Nodes[0].Entrypoint = false
				f.instanceRepo.mu.Lock()
				inst := f.instanceRepo.instances[id]
				inst.WorkflowSnapshot = snapshotMap(t, *wf)
				inst.FailedNodeID = nil
				inst.CurrentNodeID = nil
				f.instanceRepo.mu.Unlock()
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newTestFixtures()
			wf := singleNodeWorkflow()
			owner := uuid.New()
			id := uuid.New()
			seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})
			invs := &hardeningInvocationStore{InvocationStore: engine.NewMemoryInvocationStore()}
			f.engine.SetInvocationStore(invs)
			store := newMemRetryStore(f.nodeExecRepo)
			f.engine.SetRetryProgressStore(store)
			tc.mutate(f, wf, id)

			require.NoError(t, f.engine.Retry(adminCtx(owner), id, nil))
			waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
			f.engine.Shutdown()

			assert.Zero(t, invs.beginCount(), "no invocation is manufactured for an unresolvable node")
			assert.Empty(t, store.loads(), "the retry store is not consulted without a resolvable visit")
			assert.Empty(t, f.executor.getCalls(), "nothing executes without a resolvable node")
			execs, err := f.nodeExecRepo.ListByInstance(ctx, id)
			require.NoError(t, err)
			assert.Empty(t, execs)
			stored, err := f.instanceRepo.Get(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, instance.StateFailed, stored.State, "the walker's existing validation owns the failure")
		})
	}
}

func TestManualRetryEntrypointFallbackReopensEntrypointVisit(t *testing.T) {
	ctx := context.Background()
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)
	invs := engine.NewMemoryInvocationStore()
	f.engine.SetInvocationStore(invs)
	store := newMemRetryStore(f.nodeExecRepo)
	f.engine.SetRetryProgressStore(store)
	var mu sync.Mutex
	var seen []engine.StepIdentity
	calls := 0
	f.executor.onNode("A", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
		sid, _ := engine.StepIdentityFromContext(ctx)
		mu.Lock()
		seen = append(seen, sid)
		calls++
		call := calls
		mu.Unlock()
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

	// A failed row with no failed/current cursor must reopen the entrypoint's
	// open visit, the same node the walker selects on retry.
	f.instanceRepo.mu.Lock()
	inst := f.instanceRepo.instances[id]
	inst.FailedNodeID = nil
	inst.CurrentNodeID = nil
	f.instanceRepo.mu.Unlock()

	require.NoError(t, f.engine.Retry(admin, id, nil))
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	f.engine.Shutdown()
	mu.Lock()
	require.Len(t, seen, 2)
	assert.Equal(t, 2, seen[1].Attempt)
	assert.Equal(t, inv.ID, seen[1].InvocationID)
	mu.Unlock()
	final, budget, reopened, err := store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, final.Attempt)
	assert.False(t, final.Exhausted)
	require.NotNil(t, budget)
	assert.Equal(t, 2, *budget)
	assert.Equal(t, 1, reopened)
}

func TestManualRetryBudgetGrantEdges(t *testing.T) {
	cases := []struct {
		name            string
		behavior        workflow.ErrorBehavior
		initialAttempts int
	}{
		{name: "retry with zero retries grants one", behavior: workflow.ErrorBehavior{Type: "retry", Retries: 0}, initialAttempts: 1},
		{name: "retry with negative retries grants one", behavior: workflow.ErrorBehavior{Type: "retry", Retries: -3}, initialAttempts: 1},
		{name: "halt ignores a retries field", behavior: workflow.ErrorBehavior{Type: "halt", Retries: 5}, initialAttempts: 1},
		{name: "retry with two retries grants three", behavior: workflow.ErrorBehavior{Type: "retry", Retries: 2}, initialAttempts: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newTestFixtures()
			wf := singleNodeWorkflow()
			wf.Nodes[0].ErrorBehavior = tc.behavior
			f.workflowRepo.add(wf)
			invs := engine.NewMemoryInvocationStore()
			f.engine.SetInvocationStore(invs)
			store := newMemRetryStore(f.nodeExecRepo)
			f.engine.SetRetryProgressStore(store)
			var mu sync.Mutex
			var attempts []int
			calls := 0
			f.executor.onNode("A", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
				sid, _ := engine.StepIdentityFromContext(ctx)
				mu.Lock()
				attempts = append(attempts, sid.Attempt)
				calls++
				call := calls
				mu.Unlock()
				if call <= tc.initialAttempts {
					return nil, errors.New("failure")
				}
				return &engine.NodeResult{Output: map[string]any{"ok": true}}, nil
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
			assert.Equal(t, tc.initialAttempts, before.Attempt)
			assert.Nil(t, beforeBudget)
			assert.Zero(t, beforeReopened)

			require.NoError(t, f.engine.Retry(admin, id, nil))
			waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
			f.engine.Shutdown()

			mu.Lock()
			gotAttempts := append([]int(nil), attempts...)
			mu.Unlock()
			require.Len(t, gotAttempts, tc.initialAttempts+1)
			for i, a := range gotAttempts {
				assert.Equal(t, i+1, a)
			}
			final, budget, reopened, err := store.LoadRetryState(ctx, inv.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.initialAttempts+1, final.Attempt)
			assert.False(t, final.Exhausted)
			require.NotNil(t, budget)
			assert.Equal(t, 2*tc.initialAttempts, *budget, "the captured policy grants its full attempt count again")
			assert.Equal(t, 1, reopened)
		})
	}
}

func TestEngine_RetryDependencyFailuresArePersistenceErrors(t *testing.T) {
	t.Run("load retry state fails before first execution", func(t *testing.T) {
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		f.workflowRepo.add(wf)
		store := &hardeningRetryStore{RetryProgressStore: newMemRetryStore(f.nodeExecRepo)}
		store.loadErr = errors.New("journal offline")
		f.engine.SetRetryProgressStore(store)
		id, _, err := f.engine.Trigger(context.Background(), wf.Name, nil, "normal")
		require.NoError(t, err)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
		f.engine.Shutdown()
		assert.Empty(t, f.executor.getCalls())
		assertStepPersistenceEvent(t, f, id, "load retry state", "journal offline")
	})

	t.Run("next retry attempt fails before first execution", func(t *testing.T) {
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		f.workflowRepo.add(wf)
		store := &hardeningRetryStore{RetryProgressStore: newMemRetryStore(f.nodeExecRepo)}
		store.nextErr = errors.New("next attempt offline")
		f.engine.SetRetryProgressStore(store)
		id, _, err := f.engine.Trigger(context.Background(), wf.Name, nil, "normal")
		require.NoError(t, err)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
		f.engine.Shutdown()
		assert.Empty(t, f.executor.getCalls())
		assertStepPersistenceEvent(t, f, id, "next attempt offline")
	})

	inconsistent := []struct {
		name     string
		behavior workflow.ErrorBehavior
		progress func(uuid.UUID) engine.RetryProgress
		budget   *int
		next     int
	}{
		{
			name:     "zero attempt",
			progress: func(inv uuid.UUID) engine.RetryProgress { return engine.RetryProgress{InvocationID: inv, Attempt: 0} },
			next:     0,
		},
		{
			name:     "next differs from loaded position",
			progress: func(inv uuid.UUID) engine.RetryProgress { return engine.RetryProgress{InvocationID: inv, Attempt: 1} },
			next:     2,
		},
		{
			name:     "next beyond snapshot limit",
			progress: func(inv uuid.UUID) engine.RetryProgress { return engine.RetryProgress{InvocationID: inv, Attempt: 2} },
			next:     2,
		},
		{
			name:     "next beyond persisted budget",
			behavior: workflow.ErrorBehavior{Type: "retry", Retries: 5},
			progress: func(inv uuid.UUID) engine.RetryProgress { return engine.RetryProgress{InvocationID: inv, Attempt: 2} },
			budget:   hardeningIntPtr(1),
			next:     2,
		},
		{
			name:     "zero persisted budget",
			progress: func(inv uuid.UUID) engine.RetryProgress { return engine.RetryProgress{InvocationID: inv, Attempt: 1} },
			budget:   hardeningIntPtr(0),
			next:     1,
		},
		{
			name:     "negative persisted budget",
			progress: func(inv uuid.UUID) engine.RetryProgress { return engine.RetryProgress{InvocationID: inv, Attempt: 1} },
			budget:   hardeningIntPtr(-2),
			next:     1,
		},
	}
	for _, tc := range inconsistent {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestFixtures()
			wf := singleNodeWorkflow()
			wf.Nodes[0].ErrorBehavior = tc.behavior
			f.workflowRepo.add(wf)
			base := newMemRetryStore(f.nodeExecRepo)
			store := &hardeningRetryStore{RetryProgressStore: base}
			store.loadStateFn = func(_ context.Context, inv uuid.UUID) (engine.RetryProgress, *int, int, error) {
				return tc.progress(inv), tc.budget, 0, nil
			}
			store.nextOverride = hardeningIntPtr(tc.next)
			f.engine.SetRetryProgressStore(store)
			id, _, err := f.engine.Trigger(context.Background(), wf.Name, nil, "normal")
			require.NoError(t, err)
			waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
			f.engine.Shutdown()
			assert.Empty(t, f.executor.getCalls(), "an inconsistent retry position must not dispatch")
			assertStepPersistenceEvent(t, f, id, "outside 1..")
		})
	}

	t.Run("commit retry failure fails step", func(t *testing.T) {
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		wf.Nodes[0].ErrorBehavior = workflow.ErrorBehavior{Type: "retry", Retries: 1}
		f.workflowRepo.add(wf)
		store := &hardeningRetryStore{RetryProgressStore: newMemRetryStore(f.nodeExecRepo)}
		store.commitErr = errors.New("commit offline")
		f.engine.SetRetryProgressStore(store)
		f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			return nil, errors.New("provider failed")
		})
		id, _, err := f.engine.Trigger(context.Background(), wf.Name, nil, "normal")
		require.NoError(t, err)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
		f.engine.Shutdown()
		assert.Len(t, f.executor.getCalls(), 1)
		assertStepPersistenceEvent(t, f, id, "journal retry of node", "commit offline")
	})

	t.Run("next retry attempt fails after failed attempt", func(t *testing.T) {
		ctx := context.Background()
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		wf.Nodes[0].ErrorBehavior = workflow.ErrorBehavior{Type: "retry", Retries: 2}
		f.workflowRepo.add(wf)
		invs := engine.NewMemoryInvocationStore()
		f.engine.SetInvocationStore(invs)
		base := newMemRetryStore(f.nodeExecRepo)
		store := &hardeningRetryStore{RetryProgressStore: base}
		store.nextErr = errors.New("post-failure next offline")
		store.nextErrAt = 2
		f.engine.SetRetryProgressStore(store)
		f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			return nil, errors.New("provider failed")
		})
		id, _, err := f.engine.Trigger(ctx, wf.Name, nil, "normal")
		require.NoError(t, err)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
		f.engine.Shutdown()
		assert.Len(t, f.executor.getCalls(), 1)
		assertStepPersistenceEvent(t, f, id, "post-failure next offline")
		inv, err := invs.Begin(ctx, id, "A")
		require.NoError(t, err)
		live, _, _, err := base.LoadRetryState(ctx, inv.ID)
		require.NoError(t, err)
		assert.Equal(t, 2, live.Attempt, "the committed failure still advanced the live journal")
		assert.False(t, live.Exhausted)
		require.NotNil(t, live.LastExecution)
		assert.Equal(t, 1, live.LastExecution.Attempt)
	})

	inconsistentResults := []struct {
		name           string
		behavior       workflow.ErrorBehavior
		commitResult   func(engine.RetryProgress, *time.Time) engine.RetryProgress
		nextOverride   *int
		nextOverrideAt int
	}{
		{
			name: "exhausted flag missing on exhausting failure",
			commitResult: func(p engine.RetryProgress, at *time.Time) engine.RetryProgress {
				if at == nil {
					p.Exhausted = false
				}
				return p
			},
		},
		{
			name: "exhausting failure advances position",
			commitResult: func(p engine.RetryProgress, at *time.Time) engine.RetryProgress {
				if at == nil {
					p.Attempt = 2
				}
				return p
			},
		},
		{
			name:     "live failure marked exhausted",
			behavior: workflow.ErrorBehavior{Type: "retry", Retries: 1},
			commitResult: func(p engine.RetryProgress, at *time.Time) engine.RetryProgress {
				if at != nil {
					p.Exhausted = true
				}
				return p
			},
		},
		{
			name:     "live failure skips position",
			behavior: workflow.ErrorBehavior{Type: "retry", Retries: 1},
			commitResult: func(p engine.RetryProgress, at *time.Time) engine.RetryProgress {
				if at != nil {
					p.Attempt = 3
				}
				return p
			},
		},
		{
			name:     "live failure clears deadline",
			behavior: workflow.ErrorBehavior{Type: "retry", Retries: 1},
			commitResult: func(p engine.RetryProgress, at *time.Time) engine.RetryProgress {
				if at != nil {
					p.RetryNotBefore = nil
				}
				return p
			},
		},
		{
			name:           "post-failure next disagrees with advanced position",
			behavior:       workflow.ErrorBehavior{Type: "retry", Retries: 1},
			nextOverride:   hardeningIntPtr(3),
			nextOverrideAt: 2,
		},
	}
	for _, tc := range inconsistentResults {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestFixtures()
			wf := singleNodeWorkflow()
			wf.Nodes[0].ErrorBehavior = tc.behavior
			f.workflowRepo.add(wf)
			store := &hardeningRetryStore{RetryProgressStore: newMemRetryStore(f.nodeExecRepo)}
			store.commitResult = tc.commitResult
			store.nextOverride = tc.nextOverride
			store.nextOverrideAt = tc.nextOverrideAt
			f.engine.SetRetryProgressStore(store)
			f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
				return nil, errors.New("provider failed")
			})
			id, _, err := f.engine.Trigger(context.Background(), wf.Name, nil, "normal")
			require.NoError(t, err)
			waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
			f.engine.Shutdown()
			assert.Len(t, f.executor.getCalls(), 1, "an inconsistent committed journal must not dispatch another attempt")
			assertStepPersistenceEvent(t, f, id, "inconsistently")
		})
	}
}

func TestEngine_PersistedBudgetCapsRetriedAttempts(t *testing.T) {
	ctx := context.Background()
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	wf.Nodes[0].ErrorBehavior = workflow.ErrorBehavior{Type: "retry", Retries: 5, RetryDelaySeconds: 1}
	f.workflowRepo.add(wf)
	invs := engine.NewMemoryInvocationStore()
	f.engine.SetInvocationStore(invs)
	base := newMemRetryStore(f.nodeExecRepo)
	store := &hardeningRetryStore{RetryProgressStore: base}
	var once sync.Once
	store.loadStateFn = func(ctx context.Context, inv uuid.UUID) (engine.RetryProgress, *int, int, error) {
		once.Do(func() {
			base.mu.Lock()
			base.progress[inv] = engine.RetryProgress{InvocationID: inv, Attempt: 2}
			budget := 2
			base.budgets[inv] = &budget
			base.mu.Unlock()
		})
		return base.LoadRetryState(ctx, inv)
	}
	f.engine.SetRetryProgressStore(store)
	var mu sync.Mutex
	var seen []engine.StepIdentity
	f.executor.onNode("A", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
		sid, _ := engine.StepIdentityFromContext(ctx)
		mu.Lock()
		seen = append(seen, sid)
		mu.Unlock()
		return nil, errors.New("provider 900")
	})
	admin := adminCtx(uuid.New())
	id, _, err := f.engine.Trigger(admin, wf.Name, nil, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
	f.engine.Shutdown()

	mu.Lock()
	require.Len(t, seen, 1, "the persisted budget of 2 caps the snapshot policy of 6 attempts")
	assert.Equal(t, 2, seen[0].Attempt)
	mu.Unlock()
	inv, err := invs.Begin(ctx, id, "A")
	require.NoError(t, err)
	final, budget, reopened, err := base.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	assert.True(t, final.Exhausted)
	assert.Equal(t, 2, final.Attempt)
	require.NotNil(t, final.LastExecution)
	assert.Equal(t, 2, final.LastExecution.Attempt)
	require.NotNil(t, budget)
	assert.Equal(t, 2, *budget)
	assert.Zero(t, reopened)
}

func TestEngine_PersistedDeadlineWaitsOnlyRemainingDelay(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	wf.Nodes[0].ErrorBehavior = workflow.ErrorBehavior{Type: "retry", Retries: 5, RetryDelaySeconds: 30}
	f.workflowRepo.add(wf)
	invs := engine.NewMemoryInvocationStore()
	f.engine.SetInvocationStore(invs)
	base := newMemRetryStore(f.nodeExecRepo)
	deadline := time.Now().Add(150 * time.Millisecond)
	store := &hardeningRetryStore{RetryProgressStore: base}
	var once sync.Once
	store.loadStateFn = func(ctx context.Context, inv uuid.UUID) (engine.RetryProgress, *int, int, error) {
		once.Do(func() {
			base.mu.Lock()
			base.progress[inv] = engine.RetryProgress{InvocationID: inv, Attempt: 2, RetryNotBefore: &deadline}
			budget := 2
			base.budgets[inv] = &budget
			base.mu.Unlock()
		})
		return base.LoadRetryState(ctx, inv)
	}
	f.engine.SetRetryProgressStore(store)
	var mu sync.Mutex
	var started []time.Time
	var seen []engine.StepIdentity
	f.executor.onNode("A", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
		sid, _ := engine.StepIdentityFromContext(ctx)
		mu.Lock()
		seen = append(seen, sid)
		started = append(started, time.Now())
		mu.Unlock()
		return &engine.NodeResult{Output: map[string]any{"ok": true}}, nil
	})
	id, _, err := f.engine.Trigger(adminCtx(uuid.New()), wf.Name, nil, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	f.engine.Shutdown()

	mu.Lock()
	require.Len(t, seen, 1)
	assert.Equal(t, 2, seen[0].Attempt)
	require.Len(t, started, 1)
	assert.False(t, started[0].Before(deadline.Add(-50*time.Millisecond)),
		"the persisted deadline is honored, not recomputed from the 30s snapshot delay")
	mu.Unlock()
}

// An exhausted visit replays its recorded failure without asking the journal
// for a next attempt: the next number alone is never permission to execute.
func TestEngine_ExhaustedReplayDoesNotConsultNextRetryAttempt(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)
	store := &hardeningRetryStore{RetryProgressStore: newMemRetryStore(f.nodeExecRepo)}
	store.loadStateFn = func(_ context.Context, inv uuid.UUID) (engine.RetryProgress, *int, int, error) {
		return engine.RetryProgress{
			InvocationID: inv,
			Attempt:      1,
			Exhausted:    true,
			LastExecution: &instance.NodeExecution{
				Attempt: 1,
				Status:  instance.NodeStatusFailed,
				Error:   map[string]any{"error": "recorded failure"},
			},
		}, nil, 1, nil
	}
	store.nextErr = errors.New("NextRetryAttempt must not be called for an exhausted visit")
	f.engine.SetRetryProgressStore(store)

	id, _, err := f.engine.Trigger(adminCtx(uuid.New()), wf.Name, nil, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
	f.engine.Shutdown()

	assert.Empty(t, f.executor.getCalls(), "an exhausted visit must not dispatch")
	store.mu.Lock()
	nextCalls := store.nextCalls
	store.mu.Unlock()
	assert.Zero(t, nextCalls, "an exhausted visit must not ask for the next attempt")
	evs := f.eventBus.eventsOfType(id, engine.EventTypeNodeFailed)
	require.Len(t, evs, 1)
	msg, _ := evs[0].Data.(map[string]any)["error"].(string)
	assert.Contains(t, msg, "recorded failure")
	assert.NotContains(t, msg, engine.ErrStepPersistence.Error())
}

// Each manual retry of an exhausted visit grants the captured policy count
// again on top of the persisted budget rather than resetting or reusing it.
func TestManualRetryRepeatedReopenAccumulatesBudget(t *testing.T) {
	ctx := context.Background()
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	wf.Nodes[0].ErrorBehavior = workflow.ErrorBehavior{Type: "retry", Retries: 1}
	f.workflowRepo.add(wf)
	invs := engine.NewMemoryInvocationStore()
	f.engine.SetInvocationStore(invs)
	store := newMemRetryStore(f.nodeExecRepo)
	f.engine.SetRetryProgressStore(store)

	var mu sync.Mutex
	var seen []engine.StepIdentity
	calls := 0
	f.executor.onNode("A", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
		sid, _ := engine.StepIdentityFromContext(ctx)
		mu.Lock()
		seen = append(seen, sid)
		calls++
		call := calls
		mu.Unlock()
		if call <= 4 {
			return nil, errors.New("provider failure")
		}
		return &engine.NodeResult{Output: map[string]any{"ok": true}}, nil
	})
	admin := adminCtx(uuid.New())
	id, _, err := f.engine.Trigger(admin, wf.Name, nil, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
	f.engine.Shutdown()
	inv, err := invs.Begin(ctx, id, "A")
	require.NoError(t, err)

	p, b, r, err := store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	require.True(t, p.Exhausted)
	assert.Equal(t, 2, p.Attempt)
	assert.Nil(t, b)
	assert.Zero(t, r)

	require.NoError(t, f.engine.Retry(admin, id, nil))
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
	f.engine.Shutdown()
	p, b, r, err = store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	require.True(t, p.Exhausted)
	assert.Equal(t, 4, p.Attempt)
	require.NotNil(t, b)
	assert.Equal(t, 4, *b, "first reopen adds the captured two-attempt policy to the exhausted position")
	assert.Equal(t, 1, r)

	require.NoError(t, f.engine.Retry(admin, id, nil))
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	f.engine.Shutdown()
	p, b, r, err = store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	assert.Equal(t, 5, p.Attempt)
	assert.False(t, p.Exhausted)
	require.NotNil(t, b)
	assert.Equal(t, 6, *b, "the second reopen adds the policy to the persisted budget")
	assert.Equal(t, 2, r)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, 5)
	for i, sid := range seen {
		assert.Equal(t, i+1, sid.Attempt)
		assert.Equal(t, inv.ID, sid.InvocationID, "all five attempts belong to the original visit")
	}
}

// When the failed-node cursor is gone but CurrentNodeID still names the visit,
// manual Retry selects that node, not the workflow entrypoint.
func TestManualRetryCurrentNodeFallbackReopensCurrentVisit(t *testing.T) {
	ctx := context.Background()
	f := newTestFixtures()
	wf := &workflow.Workflow{
		Name: "two-node",
		Nodes: []workflow.Node{
			{ID: "A", Type: workflow.NodeTypeScript, Entrypoint: true},
			{ID: "B", Type: workflow.NodeTypeScript},
		},
		Edges: []workflow.Edge{{Source: "A", Target: "B"}},
	}
	f.workflowRepo.add(wf)
	invs := engine.NewMemoryInvocationStore()
	f.engine.SetInvocationStore(invs)
	store := newMemRetryStore(f.nodeExecRepo)
	f.engine.SetRetryProgressStore(store)

	var mu sync.Mutex
	aCalls, bCalls := 0, 0
	var bRetry engine.StepIdentity
	f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
		mu.Lock()
		aCalls++
		mu.Unlock()
		return &engine.NodeResult{Output: map[string]any{"ok": true}}, nil
	})
	f.executor.onNode("B", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
		mu.Lock()
		bCalls++
		call := bCalls
		mu.Unlock()
		if call == 1 {
			return nil, errors.New("B failed")
		}
		sid, _ := engine.StepIdentityFromContext(ctx)
		mu.Lock()
		bRetry = sid
		mu.Unlock()
		return &engine.NodeResult{Output: map[string]any{"ok": true}}, nil
	})
	admin := adminCtx(uuid.New())
	id, _, err := f.engine.Trigger(admin, wf.Name, nil, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
	f.engine.Shutdown()
	invB, err := invs.Begin(ctx, id, "B")
	require.NoError(t, err)

	current := "B"
	f.instanceRepo.mu.Lock()
	inst := f.instanceRepo.instances[id]
	inst.FailedNodeID = nil
	inst.CurrentNodeID = &current
	f.instanceRepo.mu.Unlock()

	require.NoError(t, f.engine.Retry(admin, id, nil))
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	f.engine.Shutdown()

	mu.Lock()
	assert.Equal(t, 1, aCalls, "the entrypoint A is not rerun")
	assert.Equal(t, 2, bCalls, "B reruns once on the retry")
	assert.Equal(t, 2, bRetry.Attempt)
	assert.Equal(t, invB.ID, bRetry.InvocationID)
	mu.Unlock()
	p, b, r, err := store.LoadRetryState(ctx, invB.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, p.Attempt)
	assert.False(t, p.Exhausted)
	require.NotNil(t, b)
	assert.Equal(t, 2, *b)
	assert.Equal(t, 1, r)
}

// A failed row with no journal starts its open visit at attempt 1 and is not
// treated as an exhausted visit needing a budget grant.
func TestManualRetryNewVisitStartsAtAttemptOneWithoutGrant(t *testing.T) {
	ctx := context.Background()
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	owner := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})
	invs := engine.NewMemoryInvocationStore()
	f.engine.SetInvocationStore(invs)
	store := newMemRetryStore(f.nodeExecRepo)
	f.engine.SetRetryProgressStore(store)

	var mu sync.Mutex
	var seen []engine.StepIdentity
	f.executor.onNode("A", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
		sid, _ := engine.StepIdentityFromContext(ctx)
		mu.Lock()
		seen = append(seen, sid)
		mu.Unlock()
		return &engine.NodeResult{Output: map[string]any{"ok": true}}, nil
	})

	require.NoError(t, f.engine.Retry(adminCtx(owner), id, nil))
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	f.engine.Shutdown()

	mu.Lock()
	require.Len(t, seen, 1)
	sid := seen[0]
	mu.Unlock()
	assert.Equal(t, 1, sid.Attempt)
	assert.NotEqual(t, uuid.Nil, sid.InvocationID)
	p, b, r, err := store.LoadRetryState(ctx, sid.InvocationID)
	require.NoError(t, err)
	assert.Equal(t, 1, p.Attempt)
	assert.False(t, p.Exhausted)
	assert.Nil(t, b, "no grant is persisted for a visit with no journal")
	assert.Zero(t, r)
}

// Variable edits on a failed row whose Variables map is nil must initialize it
// rather than panic, and the reopened visit must see the edited value.
func TestManualRetryVariableEditsOnNilVariables(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)
	invs := engine.NewMemoryInvocationStore()
	f.engine.SetInvocationStore(invs)
	store := newMemRetryStore(f.nodeExecRepo)
	f.engine.SetRetryProgressStore(store)

	var mu sync.Mutex
	calls := 0
	var seenName any
	f.executor.onNode("A", func(_ context.Context, _ workflow.Node, vars *variable.VariableStore) (*engine.NodeResult, error) {
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		if call == 1 {
			return nil, errors.New("first execution failed")
		}
		name, _ := vars.Get("name")
		mu.Lock()
		seenName = name
		mu.Unlock()
		return &engine.NodeResult{Output: map[string]any{"ok": true}}, nil
	})
	admin := adminCtx(uuid.New())
	id, _, err := f.engine.Trigger(admin, wf.Name, nil, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
	f.engine.Shutdown()
	f.instanceRepo.mu.Lock()
	f.instanceRepo.instances[id].Variables = nil
	f.instanceRepo.mu.Unlock()

	require.NoError(t, f.engine.Retry(admin, id, map[string]any{"name": "Alice"}))
	final := waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	f.engine.Shutdown()

	assert.Equal(t, "Alice", final.Variables["name"])
	mu.Lock()
	assert.Equal(t, "Alice", seenName)
	mu.Unlock()
}

// A failure to re-read the instance inside Retry's transition boundary leaves
// the run failed with no edits, grant, event, walker or execution.
func TestManualRetryFreshInstanceLoadFailureLeavesRunFailed(t *testing.T) {
	ctx := context.Background()
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)
	invs := engine.NewMemoryInvocationStore()
	f.engine.SetInvocationStore(invs)
	store := newMemRetryStore(f.nodeExecRepo)
	f.engine.SetRetryProgressStore(store)

	calls := 0
	f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("first execution failed")
		}
		return &engine.NodeResult{Output: map[string]any{"ok": true}}, nil
	})
	admin := adminCtx(uuid.New())
	id, _, err := f.engine.Trigger(admin, wf.Name, map[string]any{"name": "old"}, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
	f.engine.Shutdown()

	inv, err := invs.Begin(ctx, id, "A")
	require.NoError(t, err)
	before, beforeBudget, beforeReopened, err := store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	require.True(t, before.Exhausted)

	boom := errors.New("fresh instance read offline")
	var getMu sync.Mutex
	gets := 0
	f.instanceRepo.mu.Lock()
	f.instanceRepo.beforeGet = func(got uuid.UUID) {
		if got != id {
			return
		}
		getMu.Lock()
		gets++
		n := gets
		getMu.Unlock()
		if n == 2 {
			f.instanceRepo.mu.Lock()
			f.instanceRepo.getErr = boom
			f.instanceRepo.mu.Unlock()
		}
	}
	f.instanceRepo.mu.Unlock()

	err = f.engine.Retry(admin, id, map[string]any{"name": "new"})
	require.ErrorIs(t, err, boom)
	assert.ErrorContains(t, err, "failed to load instance")

	f.instanceRepo.mu.Lock()
	f.instanceRepo.getErr = nil
	f.instanceRepo.beforeGet = nil
	f.instanceRepo.mu.Unlock()

	stored, gerr := f.instanceRepo.Get(ctx, id)
	require.NoError(t, gerr)
	assert.Equal(t, instance.StateFailed, stored.State)
	assert.Equal(t, "old", stored.Variables["name"], "edits are not applied before the fresh instance load succeeds")
	assert.Empty(t, f.eventBus.eventsOfType(id, "instance.retrying"))
	assert.Empty(t, f.engine.Walkers())
	assert.Len(t, f.executor.getCalls(), 1)
	after, afterBudget, afterReopened, err := store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.Equal(t, beforeBudget, afterBudget)
	assert.Equal(t, beforeReopened, afterReopened)

	require.NoError(t, f.engine.Retry(admin, id, map[string]any{"name": "new"}))
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	f.engine.Shutdown()
	final, err := f.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "new", final.Variables["name"])
	finalProgress, finalBudget, finalReopened, err := store.LoadRetryState(ctx, inv.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, finalProgress.Attempt)
	require.NotNil(t, finalBudget)
	assert.Equal(t, 2, *finalBudget)
	assert.Equal(t, 1, finalReopened)
}

func hardeningIntPtr(v int) *int { return &v }
