package engine_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/variable"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// twoPartyBarrier releases both waiters once two of them have arrived, or
// returns an error after timeout so a broken test fails instead of hanging.
type twoPartyBarrier struct {
	mu      sync.Mutex
	arrived int
	release chan struct{}
}

func newTwoPartyBarrier() *twoPartyBarrier {
	return &twoPartyBarrier{release: make(chan struct{})}
}

func (b *twoPartyBarrier) wait(timeout time.Duration) error {
	b.mu.Lock()
	b.arrived++
	if b.arrived == 2 {
		close(b.release)
	}
	release := b.release
	b.mu.Unlock()
	select {
	case <-release:
		return nil
	case <-time.After(timeout):
		return errors.New("timed out waiting for both retry callers to read the instance")
	}
}

// arrivals reports how many callers reached the barrier. The test asserts it is
// exactly two, so the refused caller really read the stale failed row instead of
// being stopped earlier (for example by the transition's re-read).
func (b *twoPartyBarrier) arrivals() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.arrived
}

// barrierInstanceStore wraps the fixture store for the concurrency tests. The
// first two Get calls for one id can wait at a two-party barrier (Task 1) or at
// per-call before/after-read gates (Task 2), so a test controls which retry
// reads the failed row and when. It also records the writes a refused retry
// must not make: state, variable and current-node writes, plus the running
// state write itself.
type barrierInstanceStore struct {
	*mockInstanceRepo
	id      uuid.UUID
	barrier *twoPartyBarrier

	// beforeRead, when set, is consulted with the caller's context and the
	// 1-based Get number for id before the row is read. A non-nil result is
	// waited on, bounded.
	beforeRead func(ctx context.Context, n int) <-chan struct{}
	// afterRead, when set, is consulted with the 1-based Get number for id
	// after the row is read and before it is returned. A non-nil result is
	// waited on, bounded. It replaces the symmetric barrier when set.
	afterRead func(n int) <-chan struct{}
	// beforeRunningWrite, when set, runs before an id running-state write and a
	// non-nil result is waited on. It lets a test hold a retry inside its
	// walkersMu section, after the transition's re-read and before the state
	// write.
	beforeRunningWrite func() <-chan struct{}
	// replaceGet, when set, is consulted with the 1-based Get number for id and
	// the row just read; its result replaces the row and error. It lets a test
	// model a failing store or a vanished row on a chosen Get, such as the
	// transition's re-read under walkersMu.
	replaceGet func(n int, inst *instance.Instance, err error) (*instance.Instance, error)
	// beforeVariableWrite, when set, is consulted before an id variable write;
	// a non-nil error refuses the write before it reaches the store. It lets a
	// test fail a retry inside its walkersMu section after the transition's
	// checks passed, and stop failing it again afterwards.
	beforeVariableWrite func() error
	// failureTime, when set, is stamped on every failed write for id so two
	// failures cannot be told apart by their stored timestamps.
	failureTime *time.Time

	mu            sync.Mutex
	gets          int
	runningWrites int
	stateWrites   int
	varWrites     int
	cursorWrites  int
}

func (s *barrierInstanceStore) Get(ctx context.Context, id uuid.UUID) (*instance.Instance, error) {
	s.mu.Lock()
	n := 0
	if id == s.id {
		s.gets++
		n = s.gets
	}
	before, after, barrier, replace := s.beforeRead, s.afterRead, s.barrier, s.replaceGet
	s.mu.Unlock()

	if id == s.id && before != nil {
		if gate := before(ctx, n); gate != nil {
			if err := waitBarrierGate(gate, 5*time.Second); err != nil {
				return nil, err
			}
		}
	}

	inst, err := s.mockInstanceRepo.Get(ctx, id)

	if id == s.id && replace != nil {
		inst, err = replace(n, inst, err)
	}

	if id == s.id {
		switch {
		case after != nil:
			if gate := after(n); gate != nil {
				if werr := waitBarrierGate(gate, 5*time.Second); werr != nil {
					return nil, werr
				}
			}
		case barrier != nil && n <= 2:
			if berr := barrier.wait(5 * time.Second); berr != nil {
				return nil, berr
			}
		}
	}
	return inst, err
}

// awaitSignal fails the test instead of hanging when a signal it needs never
// arrives, so a missed barrier reports a failure promptly.
func awaitSignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// awaitRetry collects one retry result, bounded, so a retry stuck on a missed
// barrier fails the test instead of waiting for the suite timeout.
func awaitRetry(t *testing.T, results <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-results:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return nil
	}
}

func waitBarrierGate(gate <-chan struct{}, timeout time.Duration) error {
	select {
	case <-gate:
		return nil
	case <-time.After(timeout):
		return errors.New("timed out waiting at a retry concurrency barrier")
	}
}

func (s *barrierInstanceStore) UpdateState(ctx context.Context, id uuid.UUID, state instance.State) error {
	if id == s.id {
		s.mu.Lock()
		s.stateWrites++
		if state == instance.StateRunning {
			s.runningWrites++
		}
		block := s.beforeRunningWrite
		s.mu.Unlock()
		if state == instance.StateRunning && block != nil {
			if gate := block(); gate != nil {
				if err := waitBarrierGate(gate, 5*time.Second); err != nil {
					return err
				}
			}
		}
	}
	return s.mockInstanceRepo.UpdateState(ctx, id, state)
}

func (s *barrierInstanceStore) UpdateVariables(ctx context.Context, id uuid.UUID, variables map[string]any) error {
	if id == s.id {
		s.mu.Lock()
		s.varWrites++
		hook := s.beforeVariableWrite
		s.mu.Unlock()
		if hook != nil {
			if writeErr := hook(); writeErr != nil {
				return writeErr
			}
		}
	}
	return s.mockInstanceRepo.UpdateVariables(ctx, id, variables)
}

func (s *barrierInstanceStore) UpdateCurrentNode(ctx context.Context, id uuid.UUID, nodeID string) error {
	if id == s.id {
		s.mu.Lock()
		s.cursorWrites++
		s.mu.Unlock()
	}
	return s.mockInstanceRepo.UpdateCurrentNode(ctx, id, nodeID)
}

func (s *barrierInstanceStore) SetFailed(ctx context.Context, id uuid.UUID, failedNodeID string) error {
	if err := s.mockInstanceRepo.SetFailed(ctx, id, failedNodeID); err != nil {
		return err
	}
	if id == s.id && s.failureTime != nil {
		s.mockInstanceRepo.mu.Lock()
		if inst, ok := s.mockInstanceRepo.instances[id]; ok {
			at := *s.failureTime
			inst.UpdatedAt = at
			inst.CompletedAt = &at
		}
		s.mockInstanceRepo.mu.Unlock()
	}
	return nil
}

type instanceWriteCounts struct {
	state     int
	running   int
	variables int
	cursor    int
}

func (s *barrierInstanceStore) writeCounts() instanceWriteCounts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return instanceWriteCounts{
		state:     s.stateWrites,
		running:   s.runningWrites,
		variables: s.varWrites,
		cursor:    s.cursorWrites,
	}
}

func (s *barrierInstanceStore) runningWriteCount() int {
	return s.writeCounts().running
}

// TestEngine_ConcurrentRetriesStartOneWalker starts two retries whose initial
// reads both observe the same failed row, then holds the admitted walker inside
// its node so the registry can be observed before it exits.
func TestEngine_ConcurrentRetriesStartOneWalker(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	owner := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

	store := &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               id,
		barrier:          newTwoPartyBarrier(),
	}
	eng := wireModelPins(engine.NewEngine(
		f.workflowRepo,
		store,
		f.nodeExecRepo,
		f.snapshotRepo,
		f.userRepo,
		map[workflow.NodeType]engine.NodeExecutor{
			workflow.NodeTypeLLMCall:          f.executor,
			workflow.NodeTypeScript:           f.executor,
			workflow.NodeTypeToolCall:         f.executor,
			workflow.NodeTypeConditional:      f.executor,
			workflow.NodeTypeTransform:        f.executor,
			workflow.NodeTypeInteractiveLLM:   f.executor,
			workflow.NodeTypeInteractiveAgent: f.executor,
		},
		f.eventBus,
		f.queueManager,
		&mockQueueRepo{instRepo: f.instanceRepo},
		"",
	))

	execStarted := make(chan struct{})
	releaseExec := make(chan struct{})
	var starts atomic.Int32
	var startOnce sync.Once
	f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
		starts.Add(1)
		startOnce.Do(func() { close(execStarted) })
		<-releaseExec
		return &engine.NodeResult{Output: map[string]any{"result": "ok"}}, nil
	})

	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			errs <- eng.Retry(adminCtx(owner), id, nil)
		}()
	}

	results := make([]error, 0, 2)
	for i := 0; i < 2; i++ {
		select {
		case err := <-errs:
			results = append(results, err)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for both retries to return")
		}
	}

	select {
	case <-execStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the admitted walker to enter its node")
	}

	require.Equal(t, 2, store.barrier.arrivals(), "both retries read the failed row before either transition")

	var nilErrs, notFailedErrs int
	var notFailedErr error
	for _, err := range results {
		switch {
		case err == nil:
			nilErrs++
		case errors.Is(err, instance.ErrNotFailed):
			notFailedErrs++
			notFailedErr = err
		default:
			t.Errorf("unexpected retry error: %v", err)
		}
	}
	assert.Equal(t, 1, nilErrs, "exactly one retry is admitted")
	assert.Equal(t, 1, notFailedErrs, "the other retry is refused as not failed")
	require.Error(t, notFailedErr)
	assert.ErrorContains(t, notFailedErr, "the failure was already retried",
		"the losing caller's changed generation is the diagnostic, got %v", notFailedErr)

	require.Len(t, walkersFor(eng.Walkers(), id), 1, "exactly one walker is registered for the id")
	assert.Equal(t, int32(1), starts.Load(), "exactly one node execution starts")
	assert.Equal(t, 1, store.runningWriteCount(), "the running state is written exactly once")

	close(releaseExec)
	requireNoWalkersEventually(t, eng)
	assert.Len(t, f.executor.getCalls(), 1, "exactly one node execution happens in total")
}

func newEngineOnBarrierStore(f *testFixtures, store *barrierInstanceStore) *engine.Engine {
	return wireModelPins(engine.NewEngine(
		f.workflowRepo,
		store,
		f.nodeExecRepo,
		f.snapshotRepo,
		f.userRepo,
		map[workflow.NodeType]engine.NodeExecutor{
			workflow.NodeTypeLLMCall:          f.executor,
			workflow.NodeTypeScript:           f.executor,
			workflow.NodeTypeToolCall:         f.executor,
			workflow.NodeTypeConditional:      f.executor,
			workflow.NodeTypeTransform:        f.executor,
			workflow.NodeTypeInteractiveLLM:   f.executor,
			workflow.NodeTypeInteractiveAgent: f.executor,
		},
		f.eventBus,
		f.queueManager,
		&mockQueueRepo{instRepo: f.instanceRepo},
		"",
	))
}

func pinStoredFailureTime(t *testing.T, f *testFixtures, id uuid.UUID, at time.Time) {
	t.Helper()
	f.instanceRepo.mu.Lock()
	defer f.instanceRepo.mu.Unlock()
	inst, ok := f.instanceRepo.instances[id]
	require.True(t, ok)
	inst.UpdatedAt = at
	inst.CompletedAt = &at
}

func waitForRefailedAndExited(t *testing.T, f *testFixtures, eng *engine.Engine, id uuid.UUID) {
	t.Helper()
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
	requireNoWalkersEventually(t, eng)
	stored, err := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, instance.StateFailed, stored.State)
	require.NotNil(t, stored.FailedNodeID)
	assert.Equal(t, "A", *stored.FailedNodeID, "the retry failed again at the same node")
}

type retrySinkSnapshot struct {
	writes        instanceWriteCounts
	dismissals    int
	interventions int
	events        int
}

func snapshotRetrySinks(store *barrierInstanceStore, dis *dismissalRecorder, ivs *mockInterventionRepo, bus *mockEventBus, id uuid.UUID) retrySinkSnapshot {
	return retrySinkSnapshot{
		writes:        store.writeCounts(),
		dismissals:    dis.clearedCount(id),
		interventions: ivs.count(),
		events:        bus.eventCount(id),
	}
}

func requireRetryWroteNothing(
	t *testing.T,
	store *barrierInstanceStore,
	dis *dismissalRecorder,
	ivs *mockInterventionRepo,
	bus *mockEventBus,
	id uuid.UUID,
	before retrySinkSnapshot,
) {
	t.Helper()
	assert.Equal(t, before.writes, store.writeCounts(), "a refused retry writes no state, variable or cursor")
	assert.Equal(t, before.dismissals, dis.clearedCount(id), "a refused retry clears no dismissal")
	assert.Equal(t, before.interventions, ivs.count(), "a refused retry records no intervention")
	assert.Equal(t, before.events, bus.eventCount(id), "a refused retry publishes no event")
}

// TestEngine_RetryAfterRefailRejectsStaleRetry covers the failure the state
// re-check alone cannot catch: B read the old failure, A retried it, and A's
// walker failed again before B took the lock. The newer failure is at the same
// node and carries the same stored timestamp, so only the retry generation can
// tell it apart.
func TestEngine_RetryAfterRefailRejectsStaleRetry(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	owner := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

	fixed := time.Unix(1700000000, 0).UTC()
	pinStoredFailureTime(t, f, id, fixed)

	arrivedA := make(chan struct{})
	arrivedB := make(chan struct{})
	releaseA := make(chan struct{})
	releaseB := make(chan struct{})
	store := &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               id,
		failureTime:      &fixed,
	}
	store.afterRead = func(n int) <-chan struct{} {
		switch n {
		case 1:
			close(arrivedA)
			return releaseA
		case 2:
			close(arrivedB)
			return releaseB
		default:
			return nil
		}
	}
	eng := newEngineOnBarrierStore(f, store)

	var executions atomic.Int32
	f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
		if executions.Add(1) == 1 {
			return nil, errors.New("node A failed again")
		}
		return &engine.NodeResult{Output: map[string]any{"result": "ok"}}, nil
	})

	errA := make(chan error, 1)
	go func() { errA <- eng.Retry(adminCtx(owner), id, nil) }()
	<-arrivedA

	// B is an authorized non-owner with distinct edits, so a wrongly admitted
	// retry would leave visible writes and an intervention row.
	nonOwner := adminCtx(uuid.New())
	errB := make(chan error, 1)
	go func() {
		errB <- eng.Retry(nonOwner, id, map[string]any{"name": "from-b"})
	}()
	<-arrivedB

	close(releaseA)
	require.NoError(t, <-errA)
	waitForRefailedAndExited(t, f, eng, id)

	dis := newDismissalRecorder()
	eng.SetDismissals(dis)
	ivs := newMockInterventionRepo()
	eng.SetInterventions(ivs)
	before := snapshotRetrySinks(store, dis, ivs, f.eventBus, id)

	suspect, err := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, fixed, suspect.UpdatedAt, "both failures carry the same stored timestamp")

	close(releaseB)
	errBErr := <-errB
	require.Error(t, errBErr)
	assert.True(t, errors.Is(errBErr, instance.ErrNotFailed), "the stale retry is refused as not failed, got %v", errBErr)
	requireRetryWroteNothing(t, store, dis, ivs, f.eventBus, id, before)

	assert.Empty(t, walkersFor(eng.Walkers(), id), "the refused retry starts no walker")
	stored, err := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateFailed, stored.State, "the newer failure is still the stored state")
	require.NotNil(t, stored.FailedNodeID)
	assert.Equal(t, "A", *stored.FailedNodeID, "still failed on the same node")
	assert.Equal(t, "old", stored.Variables["name"], "B's variable edits were not written")

	callsBefore := len(f.executor.getCalls())
	require.NoError(t, eng.Retry(adminCtx(owner), id, nil), "a fresh retry is eligible")
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	requireNoWalkersEventually(t, eng)
	assert.Len(t, f.executor.getCalls(), callsBefore+1, "the fresh retry runs the node exactly once")
}

// TestEngine_RetryOverlappingAnotherRetryIsRefused pins the other side of the
// same boundary: B samples the generation, then stalls before its first read.
// A retries and fails again meanwhile. B's later read sees a failed instance,
// but its snapshot predates the winning increment, so it must be refused.
func TestEngine_RetryOverlappingAnotherRetryIsRefused(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	owner := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

	atGet := make(chan struct{})
	releaseGet := make(chan struct{})
	store := &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               id,
	}
	store.beforeRead = func(_ context.Context, n int) <-chan struct{} {
		if n == 1 {
			close(atGet)
			return releaseGet
		}
		return nil
	}
	eng := newEngineOnBarrierStore(f, store)

	var executions atomic.Int32
	f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
		if executions.Add(1) == 1 {
			return nil, errors.New("node A failed again")
		}
		return &engine.NodeResult{Output: map[string]any{"result": "ok"}}, nil
	})

	nonOwner := adminCtx(uuid.New())
	errB := make(chan error, 1)
	go func() {
		errB <- eng.Retry(nonOwner, id, map[string]any{"name": "from-b"})
	}()
	awaitSignal(t, atGet, "B to reach its first read") // B has sampled the generation and is before its first read

	errA := make(chan error, 1)
	go func() { errA <- eng.Retry(adminCtx(owner), id, nil) }()
	require.NoError(t, <-errA)
	waitForRefailedAndExited(t, f, eng, id)

	dis := newDismissalRecorder()
	eng.SetDismissals(dis)
	ivs := newMockInterventionRepo()
	eng.SetInterventions(ivs)
	before := snapshotRetrySinks(store, dis, ivs, f.eventBus, id)

	close(releaseGet)
	errBErr := <-errB
	require.Error(t, errBErr)
	assert.True(t, errors.Is(errBErr, instance.ErrNotFailed), "the pre-increment snapshot is refused as not failed, got %v", errBErr)
	requireRetryWroteNothing(t, store, dis, ivs, f.eventBus, id, before)

	assert.Empty(t, walkersFor(eng.Walkers(), id), "the refused retry starts no walker")
	stored, err := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateFailed, stored.State)
	require.NotNil(t, stored.FailedNodeID)
	assert.Equal(t, "A", *stored.FailedNodeID)

	callsBefore := len(f.executor.getCalls())
	require.NoError(t, eng.Retry(adminCtx(owner), id, nil), "a fresh retry is eligible")
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	requireNoWalkersEventually(t, eng)
	assert.Len(t, f.executor.getCalls(), callsBefore+1, "the fresh retry runs the node exactly once")
}

// TestEngine_RetryEnteringDuringTransitionIsRefused holds A inside its
// walkersMu section at the running-state write. B reaches its first Get while A
// is blocked, then reads the newer failure after A's walker has refailed. The
// Task 1 state check alone cannot refuse B (it reads failed); only the
// generation snapshot taken before A's increment can.
func TestEngine_RetryEnteringDuringTransitionIsRefused(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	owner := uuid.New()
	nonOwnerID := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

	aBlocked := make(chan struct{})
	releaseA := make(chan struct{})
	atGet := make(chan struct{})
	releaseGet := make(chan struct{})
	store := &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               id,
	}
	var blockOnce sync.Once
	store.beforeRunningWrite = func() <-chan struct{} {
		blockOnce.Do(func() { close(aBlocked) })
		return releaseA
	}
	// Gate B's first Get by caller identity rather than by Get number: the
	// number depends on how many reads A's retry makes first, so a change to
	// that path would silently stop gating B and hang the test.
	var bGets atomic.Int32
	store.beforeRead = func(ctx context.Context, _ int) <-chan struct{} {
		if who, ok := identity.FromContext(ctx); !ok || who.UserID != nonOwnerID {
			return nil
		}
		if bGets.Add(1) == 1 {
			close(atGet)
			return releaseGet
		}
		return nil
	}
	eng := newEngineOnBarrierStore(f, store)

	var executions atomic.Int32
	f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
		if executions.Add(1) == 1 {
			return nil, errors.New("node A failed again")
		}
		return &engine.NodeResult{Output: map[string]any{"result": "ok"}}, nil
	})

	errA := make(chan error, 1)
	go func() { errA <- eng.Retry(adminCtx(owner), id, nil) }()
	awaitSignal(t, aBlocked, "A to block in the running-state write") // A holds walkersMu and has not written running or started its walker

	nonOwner := adminCtx(nonOwnerID)
	errB := make(chan error, 1)
	go func() {
		errB <- eng.Retry(nonOwner, id, map[string]any{"name": "from-b"})
	}()
	awaitSignal(t, atGet, "B to reach its first instance read") // B reached its first Get while A is still blocked, before reading

	close(releaseA)
	require.NoError(t, awaitRetry(t, errA, "A's retry to return"))
	waitForRefailedAndExited(t, f, eng, id)

	dis := newDismissalRecorder()
	eng.SetDismissals(dis)
	ivs := newMockInterventionRepo()
	eng.SetInterventions(ivs)
	before := snapshotRetrySinks(store, dis, ivs, f.eventBus, id)

	close(releaseGet) // B now reads the newer failure
	errBErr := awaitRetry(t, errB, "B's retry to return")
	require.Error(t, errBErr)
	assert.True(t, errors.Is(errBErr, instance.ErrNotFailed), "the retry entering during the transition is refused, got %v", errBErr)
	requireRetryWroteNothing(t, store, dis, ivs, f.eventBus, id, before)

	assert.Empty(t, walkersFor(eng.Walkers(), id), "the refused retry starts no walker")
	assert.Len(t, f.executor.getCalls(), 1, "exactly one walker ran")
	stored, err := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateFailed, stored.State)
	require.NotNil(t, stored.FailedNodeID)
	assert.Equal(t, "A", *stored.FailedNodeID)
}

// TestEngine_StaleRetryDuringMaintenanceHoldGetsHoldError pins precedence: the
// hold is checked before the state and generation checks, so a stale caller
// gets the hold error and writes nothing. Clearing the hold lets a fresh retry
// (which samples the current generation) succeed.
func TestEngine_StaleRetryDuringMaintenanceHoldGetsHoldError(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	owner := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

	arrivedA := make(chan struct{})
	arrivedB := make(chan struct{})
	releaseA := make(chan struct{})
	releaseB := make(chan struct{})
	store := &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               id,
	}
	store.afterRead = func(n int) <-chan struct{} {
		switch n {
		case 1:
			close(arrivedA)
			return releaseA
		case 2:
			close(arrivedB)
			return releaseB
		default:
			return nil
		}
	}
	eng := newEngineOnBarrierStore(f, store)

	var executions atomic.Int32
	f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
		if executions.Add(1) == 1 {
			return nil, errors.New("node A failed again")
		}
		return &engine.NodeResult{Output: map[string]any{"result": "ok"}}, nil
	})

	errA := make(chan error, 1)
	go func() { errA <- eng.Retry(adminCtx(owner), id, nil) }()
	<-arrivedA

	nonOwner := adminCtx(uuid.New())
	errB := make(chan error, 1)
	go func() {
		errB <- eng.Retry(nonOwner, id, map[string]any{"name": "from-b"})
	}()
	<-arrivedB

	close(releaseA)
	require.NoError(t, <-errA)
	waitForRefailedAndExited(t, f, eng, id)

	dis := newDismissalRecorder()
	eng.SetDismissals(dis)
	ivs := newMockInterventionRepo()
	eng.SetInterventions(ivs)
	hold := &scriptedHold{fallback: true}
	eng.SetMaintenanceHold(hold)
	before := snapshotRetrySinks(store, dis, ivs, f.eventBus, id)

	close(releaseB)
	errBErr := <-errB
	require.Error(t, errBErr)
	assert.True(t, errors.Is(errBErr, engine.ErrMaintenanceHold), "the hold takes precedence, got %v", errBErr)
	assert.False(t, errors.Is(errBErr, instance.ErrNotFailed), "the stale caller gets the hold error, not ErrNotFailed")
	requireRetryWroteNothing(t, store, dis, ivs, f.eventBus, id, before)
	assert.Empty(t, walkersFor(eng.Walkers(), id), "the refused retry starts no walker")

	hold.setHeld(false)
	callsBefore := len(f.executor.getCalls())
	require.NoError(t, eng.Retry(adminCtx(owner), id, nil), "a fresh retry after the hold is eligible")
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	requireNoWalkersEventually(t, eng)
	assert.Len(t, f.executor.getCalls(), callsBefore+1, "the fresh retry runs the node exactly once")
}

// TestEngine_RetrySamplingCreatesNoGeneration pins that Retry's eligibility
// snapshot is a pure read. Retry is reachable with any id, including an unknown
// or unauthorized one, so sampling must not grow the process-local generation
// map; only a successful transition, which advances the counter, creates an
// entry.
func TestEngine_RetrySamplingCreatesNoGeneration(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	unknown := uuid.New()
	eng := newEngineOnBarrierStore(f, &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               unknown,
	})

	require.Error(t, eng.Retry(adminCtx(uuid.New()), unknown, nil), "an unknown id is refused")
	assert.Equal(t, 0, engine.RetryGenerationEntries(eng),
		"a refused call's snapshot leaves no generation entry")

	owner := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})
	require.NoError(t, eng.Retry(adminCtx(owner), id, nil))
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	requireNoWalkersEventually(t, eng)
	assert.Equal(t, 1, engine.RetryGenerationEntries(eng),
		"exactly one successful retry owns a generation entry")
}

// setStoredState rewrites the persisted row's state behind the engine's back,
// so a test can model another actor (a cancel, a resume) winning the race
// between a retry's eligibility read and its transition.
func setStoredState(t *testing.T, f *testFixtures, id uuid.UUID, state instance.State) {
	t.Helper()
	f.instanceRepo.mu.Lock()
	defer f.instanceRepo.mu.Unlock()
	inst, ok := f.instanceRepo.instances[id]
	require.True(t, ok, "the seeded instance must exist")
	inst.State = state
}

// TestEngine_RetryLockedReReadFailureWritesNothing covers a failing dependency
// on the transition's own re-read: the error propagates, nothing the call would
// have written is written, no walker starts, no generation is consumed, and the
// failure stays retryable.
func TestEngine_RetryLockedReReadFailureWritesNothing(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	owner := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

	errStoreDown := errors.New("instance store unavailable")
	var storeDown atomic.Bool
	storeDown.Store(true)
	store := &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               id,
		replaceGet: func(n int, inst *instance.Instance, err error) (*instance.Instance, error) {
			if n == 2 && storeDown.Load() {
				return nil, errStoreDown
			}
			return inst, err
		},
	}
	eng := newEngineOnBarrierStore(f, store)

	dis := newDismissalRecorder()
	eng.SetDismissals(dis)
	ivs := newMockInterventionRepo()
	eng.SetInterventions(ivs)
	before := snapshotRetrySinks(store, dis, ivs, f.eventBus, id)

	err := eng.Retry(adminCtx(owner), id, map[string]any{"name": "new"})
	require.Error(t, err)
	assert.ErrorContains(t, err, "failed to get instance")
	assert.True(t, errors.Is(err, errStoreDown), "the store failure is wrapped, got %v", err)
	assert.False(t, errors.Is(err, instance.ErrNotFailed), "a store failure is not a refused retry")
	requireRetryWroteNothing(t, store, dis, ivs, f.eventBus, id, before)
	assert.Empty(t, walkersFor(eng.Walkers(), id), "a failed transition starts no walker")
	assert.Empty(t, f.executor.getCalls(), "no node runs")
	assert.Equal(t, 0, engine.RetryGenerationEntries(eng), "a failed transition consumes no generation")

	stored, gerr := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, gerr)
	assert.Equal(t, instance.StateFailed, stored.State, "the row stays failed")
	assert.Equal(t, "old", stored.Variables["name"], "the caller's variable edits were not written")

	storeDown.Store(false)
	require.NoError(t, eng.Retry(adminCtx(owner), id, map[string]any{"name": "new"}),
		"the failure the call was refused for is still retryable")
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	requireNoWalkersEventually(t, eng)
	assert.Len(t, f.executor.getCalls(), 1, "the fresh retry runs the node exactly once")
}

// TestEngine_RetryLockedReReadVanishedInstanceIsNotFound covers the store
// returning no row (and no error) for the transition's re-read: the retry is
// refused as not found and writes nothing.
func TestEngine_RetryLockedReReadVanishedInstanceIsNotFound(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	owner := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

	store := &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               id,
		replaceGet: func(n int, inst *instance.Instance, err error) (*instance.Instance, error) {
			if n == 2 {
				return nil, nil
			}
			return inst, err
		},
	}
	eng := newEngineOnBarrierStore(f, store)

	dis := newDismissalRecorder()
	eng.SetDismissals(dis)
	ivs := newMockInterventionRepo()
	eng.SetInterventions(ivs)
	before := snapshotRetrySinks(store, dis, ivs, f.eventBus, id)

	err := eng.Retry(adminCtx(owner), id, map[string]any{"name": "new"})
	require.Error(t, err)
	assert.True(t, errors.Is(err, instance.ErrNotFound), "a vanished row is refused as not found, got %v", err)
	requireRetryWroteNothing(t, store, dis, ivs, f.eventBus, id, before)
	assert.Empty(t, walkersFor(eng.Walkers(), id), "a vanished row starts no walker")
	assert.Empty(t, f.executor.getCalls(), "no node runs")
	assert.Equal(t, 0, engine.RetryGenerationEntries(eng), "a failed transition consumes no generation")

	stored, gerr := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, gerr)
	assert.Equal(t, instance.StateFailed, stored.State, "the row stays failed")
	assert.Equal(t, "old", stored.Variables["name"], "the caller's variable edits were not written")
}

// TestEngine_RetryRefusedWhenRunLeftFailedBeforeTheLock covers the row leaving
// failed between the caller's eligibility read and the transition: only the
// re-read under walkersMu can see it, and the refused call writes nothing.
func TestEngine_RetryRefusedWhenRunLeftFailedBeforeTheLock(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	owner := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

	arrived := make(chan struct{})
	releaseRead := make(chan struct{})
	store := &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               id,
	}
	store.afterRead = func(n int) <-chan struct{} {
		if n == 1 {
			close(arrived)
			return releaseRead
		}
		return nil
	}
	eng := newEngineOnBarrierStore(f, store)

	dis := newDismissalRecorder()
	eng.SetDismissals(dis)
	ivs := newMockInterventionRepo()
	eng.SetInterventions(ivs)

	errCh := make(chan error, 1)
	go func() { errCh <- eng.Retry(adminCtx(owner), id, map[string]any{"name": "new"}) }()
	<-arrived // the caller read the failed row and passed its eligibility checks

	setStoredState(t, f, id, instance.StateCancelled)
	before := snapshotRetrySinks(store, dis, ivs, f.eventBus, id)
	close(releaseRead)

	err := <-errCh
	require.Error(t, err)
	assert.ErrorContains(t, err, "is not failed (state: cancelled)")
	assert.True(t, errors.Is(err, instance.ErrNotFailed), "a row that left failed is refused as not failed, got %v", err)
	requireRetryWroteNothing(t, store, dis, ivs, f.eventBus, id, before)
	assert.Empty(t, walkersFor(eng.Walkers(), id), "the refused retry starts no walker")
	assert.Empty(t, f.executor.getCalls(), "no node runs")
	assert.Equal(t, 0, engine.RetryGenerationEntries(eng), "a refused transition consumes no generation")

	stored, gerr := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, gerr)
	assert.Equal(t, instance.StateCancelled, stored.State, "the row that left failed is untouched")
	assert.Equal(t, "old", stored.Variables["name"], "the caller's variable edits were not written")
}

// TestEngine_RetryGenerationIsPerInstance pins that the generation is keyed by
// instance id: retrying one failed run must not stale another run's snapshot.
func TestEngine_RetryGenerationIsPerInstance(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	owner := uuid.New()
	firstID := uuid.New()
	secondID := uuid.New()
	seedFailedRetryable(t, f, firstID, owner, wf, map[string]any{"name": "first"})
	seedFailedRetryable(t, f, secondID, owner, wf, map[string]any{"name": "second"})

	atGet := make(chan struct{})
	releaseGet := make(chan struct{})
	store := &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               secondID,
	}
	store.beforeRead = func(_ context.Context, n int) <-chan struct{} {
		if n == 1 {
			close(atGet)
			return releaseGet
		}
		return nil
	}
	eng := newEngineOnBarrierStore(f, store)

	errSecond := make(chan error, 1)
	go func() { errSecond <- eng.Retry(adminCtx(owner), secondID, nil) }()
	<-atGet // the second instance's caller has already sampled its own generation

	require.NoError(t, eng.Retry(adminCtx(owner), firstID, nil), "the other instance is retryable")
	waitForInstance(t, f.instanceRepo, firstID, 5*time.Second, instance.StateCompleted)

	close(releaseGet)
	require.NoError(t, <-errSecond,
		"retrying another instance does not consume this instance's generation")
	waitForInstance(t, f.instanceRepo, secondID, 5*time.Second, instance.StateCompleted)
	requireNoWalkersEventually(t, eng)
	assert.Len(t, f.executor.getCalls(), 2, "each retry runs its node exactly once")
	assert.Equal(t, 2, engine.RetryGenerationEntries(eng), "each retried instance owns its own generation")
}

// TestEngine_FailedTransitionConsumesNoGeneration pins that only a successful
// transition advances the generation: when a write after the checks fails, a
// caller whose snapshot predates the attempt is still eligible for the same
// failure.
func TestEngine_FailedTransitionConsumesNoGeneration(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	owner := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

	errVarWrite := errors.New("variable write failed")
	var failVarWrite atomic.Bool
	failVarWrite.Store(true)
	arrivedA := make(chan struct{})
	releaseA := make(chan struct{})
	atGetB := make(chan struct{})
	releaseB := make(chan struct{})
	store := &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               id,
		beforeVariableWrite: func() error {
			if failVarWrite.Load() {
				return errVarWrite
			}
			return nil
		},
	}
	store.afterRead = func(n int) <-chan struct{} {
		if n == 1 {
			close(arrivedA)
			return releaseA
		}
		return nil
	}
	store.beforeRead = func(_ context.Context, n int) <-chan struct{} {
		if n == 2 {
			close(atGetB)
			return releaseB
		}
		return nil
	}
	eng := newEngineOnBarrierStore(f, store)

	errA := make(chan error, 1)
	go func() { errA <- eng.Retry(adminCtx(owner), id, map[string]any{"name": "from-a"}) }()
	<-arrivedA // A read the failed row and is held before its transition

	errB := make(chan error, 1)
	go func() { errB <- eng.Retry(adminCtx(owner), id, nil) }()
	<-atGetB // B sampled the generation and is held before its first read

	close(releaseA)
	errAErr := <-errA
	require.Error(t, errAErr)
	assert.ErrorContains(t, errAErr, "failed to update variables")
	assert.True(t, errors.Is(errAErr, errVarWrite), "the write failure is wrapped, got %v", errAErr)
	assert.Equal(t, 0, store.runningWriteCount(), "A never reached the running write")
	assert.Empty(t, walkersFor(eng.Walkers(), id), "the failed transition starts no walker")
	assert.Empty(t, f.executor.getCalls(), "no node runs")
	assert.Equal(t, 0, engine.RetryGenerationEntries(eng),
		"a transition that wrote nothing consumes no generation")

	stored, gerr := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, gerr)
	assert.Equal(t, instance.StateFailed, stored.State, "the row stays failed")
	assert.Equal(t, "old", stored.Variables["name"], "A's variable edits were not written")

	failVarWrite.Store(false)
	close(releaseB)
	require.NoError(t, <-errB, "a snapshot predating a failed transition is still eligible")
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	requireNoWalkersEventually(t, eng)
	assert.Len(t, f.executor.getCalls(), 1, "only the admitted retry runs the node")
	assert.Equal(t, 1, engine.RetryGenerationEntries(eng),
		"repeated attempts on one instance still own a single generation entry")
}

// TestEngine_RetryAppliesEditsToTheRereadInstance pins that the transition's
// writes act on the instance it re-read under walkersMu, not on the caller's
// eligibility copy: a variable another actor wrote between the two reads
// survives the retry's edits.
func TestEngine_RetryAppliesEditsToTheRereadInstance(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)

	owner := uuid.New()
	id := uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

	arrived := make(chan struct{})
	releaseRead := make(chan struct{})
	store := &barrierInstanceStore{
		mockInstanceRepo: f.instanceRepo,
		id:               id,
	}
	store.afterRead = func(n int) <-chan struct{} {
		if n == 1 {
			close(arrived)
			return releaseRead
		}
		return nil
	}
	eng := newEngineOnBarrierStore(f, store)

	errCh := make(chan error, 1)
	go func() { errCh <- eng.Retry(adminCtx(owner), id, map[string]any{"name": "new"}) }()
	<-arrived // the caller's eligibility copy is now stale

	f.instanceRepo.mu.Lock()
	f.instanceRepo.instances[id].Variables["other"] = "kept"
	f.instanceRepo.mu.Unlock()
	close(releaseRead)

	require.NoError(t, <-errCh)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	requireNoWalkersEventually(t, eng)

	stored, gerr := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, gerr)
	assert.Equal(t, "new", stored.Variables["name"], "the caller's edit is applied")
	assert.Equal(t, "kept", stored.Variables["other"],
		"the retry writes the re-read instance, so a concurrent variable survives")
}
