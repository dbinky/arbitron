package engine_test

import (
	"context"
	"errors"
	"fmt"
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

// G-41: instance.failed is a terminal announcement, so it is published only
// after the failed state is stored (the failure sibling of G-40's completion
// rule). Each publisher is driven with the failed write accepted (control) and
// refused (nothing stored): a refused write leaves the run running and must
// announce nothing.

var errFailedWriteRefused = errors.New("injected failed-state write refusal")

// waitWalkerGone waits until the run's walker has exited, so every event it
// would publish has been published.
func waitWalkerGone(t *testing.T, eng *engine.Engine, id uuid.UUID) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, w := range eng.Walkers() {
			if w.InstanceID == id {
				return false
			}
		}
		return true
	}, 5*time.Second, 10*time.Millisecond)
}

func assertFailurePublication(t *testing.T, bus *mockEventBus, repo *mockInstanceRepo, id uuid.UUID, refused bool) {
	t.Helper()
	got, err := repo.Get(context.Background(), id)
	require.NoError(t, err)
	failed := bus.eventsOfType(id, engine.EventTypeInstanceFailed)
	if refused {
		assert.Empty(t, failed, "a failure that was not stored must not be announced")
		assert.Equal(t, instance.StateRunning, got.State, "the refused write leaves the canonical state running")
		return
	}
	assert.Len(t, failed, 1)
	assert.Equal(t, instance.StateFailed, got.State)
}

func TestFailedWritePublication_HaltPublishesOnlyAStoredFailure(t *testing.T) {
	for _, refused := range []bool{false, true} {
		t.Run(fmt.Sprintf("refused=%v", refused), func(t *testing.T) {
			f := newTestFixtures()
			t.Cleanup(f.engine.Shutdown)
			f.workflowRepo.add(errorWorkflow(workflow.ErrorBehavior{Type: "halt"}))
			f.executor.onNode("B", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
				return nil, fmt.Errorf("node B exploded")
			})
			if refused {
				f.instanceRepo.setFailedErr = errFailedWriteRefused
			}
			id, _, err := f.engine.Trigger(context.Background(), "error-wf", nil, "normal")
			require.NoError(t, err)
			require.Eventually(t, func() bool { return len(f.executor.getCalls()) >= 2 }, 5*time.Second, 10*time.Millisecond)
			waitWalkerGone(t, f.engine, id)
			assertFailurePublication(t, f.eventBus, f.instanceRepo, id, refused)
		})
	}
}

func TestFailedWritePublication_PanicRecoveryPublishesOnlyAStoredFailure(t *testing.T) {
	for _, refused := range []bool{false, true} {
		t.Run(fmt.Sprintf("refused=%v", refused), func(t *testing.T) {
			f := newTestFixtures()
			t.Cleanup(f.engine.Shutdown)
			f.workflowRepo.add(linearWorkflow())
			f.executor.onNode("B", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
				panic("node B panicked")
			})
			if refused {
				f.instanceRepo.setFailedErr = errFailedWriteRefused
			}
			id, _, err := f.engine.Trigger(context.Background(), "linear-wf", nil, "normal")
			require.NoError(t, err)
			require.Eventually(t, func() bool { return len(f.executor.getCalls()) >= 2 }, 5*time.Second, 10*time.Millisecond)
			waitWalkerGone(t, f.engine, id)
			assertFailurePublication(t, f.eventBus, f.instanceRepo, id, refused)
		})
	}
}

func TestFailedWritePublication_GroupFinalizationPublishesOnlyAStoredFailure(t *testing.T) {
	for _, refused := range []bool{false, true} {
		t.Run(fmt.Sprintf("refused=%v", refused), func(t *testing.T) {
			f := newFinalizeFixture(t, workflow.GroupGatherResultsAndFiles, instance.GroupRunRunning, true)
			f.area.finalizeErr = errors.New("disk full")
			if refused {
				f.instanceRepo.setFailedErr = errFailedWriteRefused
			}
			require.NoError(t, f.engine.StartInstance(context.Background(), f.taskID))
			f.waitForLog(t, "FinalizeTask")
			waitWalkerGone(t, f.engine, f.taskID)
			assertFailurePublication(t, f.eventBus, f.instanceRepo, f.taskID, refused)
		})
	}
}
