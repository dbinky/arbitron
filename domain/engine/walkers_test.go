package engine_test

import (
	"context"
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

// walkersFor returns the report entries for one instance id.
func walkersFor(infos []engine.WalkerInfo, id uuid.UUID) []engine.WalkerInfo {
	var out []engine.WalkerInfo
	for _, info := range infos {
		if info.InstanceID == id {
			out = append(out, info)
		}
	}
	return out
}

// requireNoWalkersEventually waits until the registry has drained, which
// happens in the walker's last deferred step, after its terminal write.
func requireNoWalkersEventually(t *testing.T, eng *engine.Engine) {
	t.Helper()
	require.Eventually(t, func() bool {
		return len(eng.Walkers()) == 0
	}, 5*time.Second, 10*time.Millisecond, "the walker registration must end with the walker")
}

// spawnThenParkWorkflow blocks in a spawn node and has a following node, so a
// paused walker parks instead of completing the graph.
func spawnThenParkWorkflow() *workflow.Workflow {
	return &workflow.Workflow{
		Name: "spawn-then-park-wf",
		Nodes: []workflow.Node{
			{ID: "S", Type: workflow.NodeTypeSpawnWorkflow, Entrypoint: true},
			{ID: "B", Type: workflow.NodeTypeScript},
		},
		Edges: []workflow.Edge{{Source: "S", Target: "B"}},
	}
}

func TestWalkers(t *testing.T) {
	t.Run("a walker inside a script node is listed until the run ends", func(t *testing.T) {
		f := newTestFixtures()
		f.workflowRepo.add(singleNodeWorkflow())

		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			once.Do(func() { close(started) })
			<-release
			return &engine.NodeResult{Output: map[string]any{}}, nil
		})

		id, _, err := f.engine.Trigger(context.Background(), "single-wf", nil, "normal")
		require.NoError(t, err)
		<-started

		infos := f.engine.Walkers()
		require.Len(t, infos, 1)
		assert.Equal(t, id, infos[0].InstanceID)
		assert.Equal(t, "A", infos[0].NodeID, "the walker reports the node it is executing")
		assert.Equal(t, "script", infos[0].NodeType)
		assert.False(t, infos[0].Since.IsZero(), "a registration carries when it started")

		close(release)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
		requireNoWalkersEventually(t, f.engine)
	})

	t.Run("Pause leaves the walker listed until its spawn node returns, then it parks", func(t *testing.T) {
		f := newTestFixtures()
		f.workflowRepo.add(spawnThenParkWorkflow())
		f.engine.RegisterExecutor(workflow.NodeTypeSpawnWorkflow, f.executor)

		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		f.executor.onNode("S", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			once.Do(func() { close(started) })
			<-release
			return &engine.NodeResult{Output: map[string]any{}}, nil
		})

		id, _, err := f.engine.Trigger(context.Background(), "spawn-then-park-wf", nil, "normal")
		require.NoError(t, err)
		<-started

		require.NoError(t, f.engine.Pause(bgAdmin(), id))

		infos := walkersFor(f.engine.Walkers(), id)
		require.Len(t, infos, 1, "a paused walker inside its node stays listed until the node returns")
		assert.Equal(t, "S", infos[0].NodeID)
		assert.Equal(t, "spawn_workflow", infos[0].NodeType)

		close(release)

		require.Eventually(t, func() bool {
			inst, gerr := f.instanceRepo.Get(context.Background(), id)
			return gerr == nil && inst.State == instance.StatePaused
		}, 5*time.Second, 10*time.Millisecond, "the released walker parks at the pause")
		requireNoWalkersEventually(t, f.engine)
	})

	t.Run("Cancel leaves the walker listed until its spawn node returns", func(t *testing.T) {
		f := newTestFixtures()
		f.workflowRepo.add(spawnThenParkWorkflow())
		f.engine.RegisterExecutor(workflow.NodeTypeSpawnWorkflow, f.executor)

		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		f.executor.onNode("S", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			once.Do(func() { close(started) })
			<-release
			return &engine.NodeResult{Output: map[string]any{}}, nil
		})

		id, _, err := f.engine.Trigger(context.Background(), "spawn-then-park-wf", nil, "normal")
		require.NoError(t, err)
		<-started

		require.NoError(t, f.engine.Cancel(bgAdmin(), id))

		infos := walkersFor(f.engine.Walkers(), id)
		require.Len(t, infos, 1, "a cancelled walker inside its node stays listed until the node returns")
		assert.Equal(t, "S", infos[0].NodeID)

		close(release)

		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCancelled)
		requireNoWalkersEventually(t, f.engine)
	})

	t.Run("two registrations under one instance id are both live until each exits", func(t *testing.T) {
		f := newTestFixtures()
		f.workflowRepo.add(&workflow.Workflow{
			Name:  "two-walkers-wf",
			Nodes: []workflow.Node{{ID: "S", Type: workflow.NodeTypeSpawnWorkflow, Entrypoint: true}},
		})
		f.engine.RegisterExecutor(workflow.NodeTypeSpawnWorkflow, f.executor)

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var calls int32
		var once sync.Once
		f.executor.onNode("S", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			if atomic.AddInt32(&calls, 1) == 1 {
				once.Do(func() { close(firstStarted) })
				<-releaseFirst
			}
			return &engine.NodeResult{Output: map[string]any{}}, nil
		})

		id, _, err := f.engine.Trigger(context.Background(), "two-walkers-wf", nil, "normal")
		require.NoError(t, err)
		<-firstStarted

		// A second walker for the same instance runs to completion while the
		// first is still inside its node.
		require.NoError(t, f.engine.StartInstance(context.Background(), id))
		require.Eventually(t, func() bool {
			inst, gerr := f.instanceRepo.Get(context.Background(), id)
			return gerr == nil && inst.State == instance.StateCompleted
		}, 5*time.Second, 10*time.Millisecond)

		infos := walkersFor(f.engine.Walkers(), id)
		require.Len(t, infos, 1, "the blocked predecessor stays listed after its successor finished")
		assert.Equal(t, "S", infos[0].NodeID)

		close(releaseFirst)
		requireNoWalkersEventually(t, f.engine)
	})

	t.Run("a panicking node stays listed until its terminal write finishes", func(t *testing.T) {
		f := newTestFixtures()
		f.workflowRepo.add(singleNodeWorkflow())
		f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			panic("executor exploded")
		})

		writeReached := make(chan struct{})
		releaseWrite := make(chan struct{})
		var once sync.Once
		f.instanceRepo.beforeSetFailed = func(uuid.UUID) {
			once.Do(func() { close(writeReached) })
			<-releaseWrite
		}

		id, _, err := f.engine.Trigger(context.Background(), "single-wf", nil, "normal")
		require.NoError(t, err)
		<-writeReached

		infos := walkersFor(f.engine.Walkers(), id)
		require.Len(t, infos, 1, "panic recovery runs before deregistration; the terminal write is not done")

		close(releaseWrite)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateFailed)
		requireNoWalkersEventually(t, f.engine)
	})

	t.Run("a retry admitted on a clear read holds the registry until its walker exists", func(t *testing.T) {
		f := newTestFixtures()
		wf := singleNodeWorkflow()
		owner := uuid.New()
		id := uuid.New()
		seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})

		writeReached := make(chan struct{})
		releaseWrite := make(chan struct{})
		var writeOnce sync.Once
		f.instanceRepo.beforeUpdateVariables = func(got uuid.UUID) {
			if got == id {
				writeOnce.Do(func() { close(writeReached) })
				<-releaseWrite
			}
		}

		// Block the retried run's node so its registration stays observable.
		execStarted := make(chan struct{})
		releaseExec := make(chan struct{})
		var execOnce sync.Once
		f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			execOnce.Do(func() { close(execStarted) })
			<-releaseExec
			return &engine.NodeResult{Output: map[string]any{}}, nil
		})

		hold := &scriptedHold{reads: []bool{false}, fallback: true}
		f.engine.SetMaintenanceHold(hold)

		retryErr := make(chan error, 1)
		go func() {
			retryErr <- f.engine.Retry(adminCtx(owner), id, map[string]any{"name": "new"})
		}()
		<-writeReached

		// The hold rises after the clear read: the retry is already committed to
		// running and its writes must finish before Walkers can observe it.
		hold.setHeld(true)

		walkersCh := make(chan []engine.WalkerInfo, 1)
		go func() { walkersCh <- f.engine.Walkers() }()
		select {
		case <-walkersCh:
			t.Fatal("Walkers returned inside the retry's transition section")
		case <-time.After(100 * time.Millisecond):
		}

		close(releaseWrite)
		require.NoError(t, <-retryErr)

		infos := walkersFor(<-walkersCh, id)
		require.Len(t, infos, 1, "the admitted retry is visible with its walker")

		<-execStarted
		latest := walkersFor(f.engine.Walkers(), id)
		require.Len(t, latest, 1)
		assert.Equal(t, "A", latest[0].NodeID, "the retried walker reports the node it is executing")
		close(releaseExec)
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
		requireNoWalkersEventually(t, f.engine)
	})
}
