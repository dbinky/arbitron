package engine_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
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

// barrierInstanceStore wraps the fixture store: the first two Get calls for one
// id read the row and then wait at a two-party barrier, so both retry callers
// can pass the failed-state check before either transition starts. It also
// counts the running-state writes for that id.
type barrierInstanceStore struct {
	*mockInstanceRepo
	id      uuid.UUID
	barrier *twoPartyBarrier

	mu            sync.Mutex
	gets          int
	runningWrites int
}

func (s *barrierInstanceStore) Get(ctx context.Context, id uuid.UUID) (*instance.Instance, error) {
	s.mu.Lock()
	gate := id == s.id && s.gets < 2
	if gate {
		s.gets++
	}
	s.mu.Unlock()

	inst, err := s.mockInstanceRepo.Get(ctx, id)
	if gate {
		if berr := s.barrier.wait(5 * time.Second); berr != nil {
			return nil, berr
		}
	}
	return inst, err
}

func (s *barrierInstanceStore) UpdateState(ctx context.Context, id uuid.UUID, state instance.State) error {
	if id == s.id && state == instance.StateRunning {
		s.mu.Lock()
		s.runningWrites++
		s.mu.Unlock()
	}
	return s.mockInstanceRepo.UpdateState(ctx, id, state)
}

func (s *barrierInstanceStore) runningWriteCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runningWrites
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
	for _, err := range results {
		switch {
		case err == nil:
			nilErrs++
		case errors.Is(err, instance.ErrNotFailed):
			notFailedErrs++
		default:
			t.Errorf("unexpected retry error: %v", err)
		}
	}
	assert.Equal(t, 1, nilErrs, "exactly one retry is admitted")
	assert.Equal(t, 1, notFailedErrs, "the other retry is refused as not failed")

	require.Len(t, walkersFor(eng.Walkers(), id), 1, "exactly one walker is registered for the id")
	assert.Equal(t, int32(1), starts.Load(), "exactly one node execution starts")
	assert.Equal(t, 1, store.runningWriteCount(), "the running state is written exactly once")

	close(releaseExec)
	requireNoWalkersEventually(t, eng)
	assert.Len(t, f.executor.getCalls(), 1, "exactly one node execution happens in total")
}
