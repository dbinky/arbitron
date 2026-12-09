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

// scriptedHold answers a script of reads, then falls back to fallback. Tests
// use the script to model a hold raised between two reads and the fallback for
// a hold that stays raised.
type scriptedHold struct {
	mu       sync.Mutex
	reads    []bool
	fallback bool
	calls    int
}

func (h *scriptedHold) Held(context.Context) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls++
	if len(h.reads) > 0 {
		v := h.reads[0]
		h.reads = h.reads[1:]
		return v
	}
	return h.fallback
}

func (h *scriptedHold) setHeld(held bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fallback = held
}

func (h *scriptedHold) callCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

// seedFailedRetryable records a failed, retryable instance directly so a test
// can control the row it starts from.
func seedFailedRetryable(t *testing.T, f *testFixtures, id, owner uuid.UUID, wf *workflow.Workflow, vars map[string]any) {
	t.Helper()
	node := "A"
	now := time.Now().Add(-time.Minute)
	cpVars := make(map[string]any, len(vars))
	for k, v := range vars {
		cpVars[k] = v
	}
	f.instanceRepo.mu.Lock()
	f.instanceRepo.instances[id] = &instance.Instance{
		ID:                id,
		OwnerID:           owner,
		WorkflowName:      wf.Name,
		WorkflowSnapshot:  snapshotMap(t, *wf),
		Visibility:        instance.VisibilityPrivate,
		State:             instance.StateFailed,
		Variables:         cpVars,
		OriginalVariables: cpVars,
		CurrentNodeID:     &node,
		FailedNodeID:      &node,
		CompletedAt:       &now,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	f.instanceRepo.mu.Unlock()
}

func TestRetry_MaintenanceHold(t *testing.T) {
	t.Run("held from the start writes nothing and never runs the executor", func(t *testing.T) {
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		owner := uuid.New()
		id := uuid.New()
		seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

		dis := newDismissalRecorder()
		viewer := uuid.New()
		require.NoError(t, dis.Dismiss(context.Background(), viewer, id))
		f.engine.SetDismissals(dis)

		hold := &scriptedHold{fallback: true}
		f.engine.SetMaintenanceHold(hold)

		err := f.engine.Retry(adminCtx(owner), id, map[string]any{"name": "new"})
		require.Error(t, err)
		assert.True(t, errors.Is(err, engine.ErrMaintenanceHold), "retry refused by the hold, got %v", err)

		stored, gerr := f.instanceRepo.Get(context.Background(), id)
		require.NoError(t, gerr)
		assert.Equal(t, instance.StateFailed, stored.State, "the row is unchanged")
		assert.Equal(t, "old", stored.Variables["name"], "variable edits are not persisted")
		assert.Equal(t, 0, dis.clearedCount(id), "dismissals are not cleared")
		assert.Empty(t, f.executor.getCalls(), "the executor never runs")
		assert.Equal(t, 1, hold.callCount())
	})

	t.Run("a hold raised while authorization's lookup is blocked still refuses", func(t *testing.T) {
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		owner := uuid.New()
		id := uuid.New()
		seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

		reached := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		f.instanceRepo.beforeGet = func(got uuid.UUID) {
			if got == id {
				once.Do(func() { close(reached) })
				<-release
			}
		}

		hold := &scriptedHold{}
		f.engine.SetMaintenanceHold(hold)

		errCh := make(chan error, 1)
		go func() {
			errCh <- f.engine.Retry(adminCtx(owner), id, map[string]any{"name": "new"})
		}()

		<-reached
		hold.setHeld(true)
		close(release)

		err := <-errCh
		require.Error(t, err)
		assert.True(t, errors.Is(err, engine.ErrMaintenanceHold), "retry refused by the hold, got %v", err)

		stored, gerr := f.instanceRepo.Get(context.Background(), id)
		require.NoError(t, gerr)
		assert.Equal(t, instance.StateFailed, stored.State)
		assert.Equal(t, "old", stored.Variables["name"])
		assert.Empty(t, f.executor.getCalls(), "the executor never runs")
	})

	t.Run("while held, existing authorization and state errors keep their order", func(t *testing.T) {
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		owner := uuid.New()
		failedID := uuid.New()
		seedFailedRetryable(t, f, failedID, owner, wf, map[string]any{"name": "old"})
		hiddenID := uuid.New()
		seedFailedRetryable(t, f, hiddenID, uuid.New(), wf, map[string]any{"name": "old"})

		completedID := uuid.New()
		seedFailedRetryable(t, f, completedID, owner, wf, map[string]any{"name": "old"})
		f.instanceRepo.mu.Lock()
		f.instanceRepo.instances[completedID].State = instance.StateCompleted
		f.instanceRepo.mu.Unlock()

		hold := &scriptedHold{fallback: true}
		f.engine.SetMaintenanceHold(hold)

		assert.ErrorIs(t, f.engine.Retry(context.Background(), failedID, nil), instance.ErrNotFound,
			"no identity is still hidden as not found")
		assert.ErrorIs(t, f.engine.Retry(userCtx(uuid.New()), hiddenID, nil), instance.ErrNotFound,
			"a non-viewer is still hidden as not found")
		assert.ErrorIs(t, f.engine.Retry(adminCtx(owner), completedID, nil), instance.ErrNotFailed,
			"a non-failed instance is still refused as not failed")
		assert.Equal(t, 0, hold.callCount(), "the hold is read only after the existing checks")
	})

	t.Run("a failing running transition leaves no walker and starts no run", func(t *testing.T) {
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		owner := uuid.New()
		id := uuid.New()
		seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

		boom := errors.New("database unavailable")
		f.instanceRepo.mu.Lock()
		f.instanceRepo.updateStateErr = boom
		f.instanceRepo.mu.Unlock()

		hold := &scriptedHold{reads: []bool{false}, fallback: true}
		f.engine.SetMaintenanceHold(hold)

		err := f.engine.Retry(adminCtx(owner), id, map[string]any{"name": "new"})
		require.ErrorIs(t, err, boom)
		assert.Equal(t, 1, hold.callCount(), "the clear read happened before the failed transition")

		stored, gerr := f.instanceRepo.Get(context.Background(), id)
		require.NoError(t, gerr)
		assert.Equal(t, instance.StateFailed, stored.State, "a failed transition does not leave the row running")
		assert.Empty(t, f.engine.Walkers(), "nothing is registered when the running transition fails")
		assert.Empty(t, f.executor.getCalls(), "the executor never runs")
	})

	t.Run("a clear hold proceeds as today", func(t *testing.T) {
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		owner := uuid.New()
		id := uuid.New()
		seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})
		f.executor.onNode("A", func(_ context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
			return &engine.NodeResult{Output: map[string]any{"result": "ok"}}, nil
		})

		hold := &scriptedHold{reads: []bool{false}, fallback: true}
		f.engine.SetMaintenanceHold(hold)

		require.NoError(t, f.engine.Retry(adminCtx(owner), id, map[string]any{"name": "new"}))
		stored := waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
		assert.Equal(t, "new", stored.Variables["name"])
		assert.Equal(t, 1, hold.callCount())
	})

	t.Run("no hold set proceeds as today", func(t *testing.T) {
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		owner := uuid.New()
		id := uuid.New()
		seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})
		f.executor.onNode("A", func(_ context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
			return &engine.NodeResult{Output: map[string]any{"result": "ok"}}, nil
		})

		require.NoError(t, f.engine.Retry(adminCtx(owner), id, nil))
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
	})
}
