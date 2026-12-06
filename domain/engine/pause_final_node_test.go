package engine_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/variable"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pause that lands while the FINAL node is in flight must not leave the run
// parked with current_node_id naming the node that already finished: Resume
// restarts at current_node_id, so that would run the node a second time and
// repeat its side effects. There is no next iteration to park before either,
// so the run completes. The node must run exactly once, and a Resume of the
// completed run is a no-op error.
func TestEngine_PauseDuringFinalNodeCompletesWithoutRerun(t *testing.T) {
	f := newTestFixtures()
	f.workflowRepo.add(&workflow.Workflow{
		Name: "pause-final-wf",
		Nodes: []workflow.Node{
			{ID: "A", Type: workflow.NodeTypeScript, Entrypoint: true},
			{ID: "B", Type: workflow.NodeTypeScript},
		},
		Edges: []workflow.Edge{{Source: "A", Target: "B"}},
	})

	var bCalls atomic.Int32
	bStarted := make(chan struct{})
	bDone := make(chan struct{})
	f.executor.onNode("B", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
		bCalls.Add(1)
		close(bStarted)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-bDone:
			return &engine.NodeResult{Output: map[string]any{"result": "ok"}}, nil
		}
	})

	id, _, err := f.engine.Trigger(context.Background(), "pause-final-wf", nil, "normal")
	require.NoError(t, err)
	<-bStarted

	require.NoError(t, f.engine.Pause(bgAdmin(), id))
	close(bDone)
	f.engine.Shutdown()

	inst, err := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateCompleted, inst.State,
		"a pause that lands during the final node must not be parked for Resume to re-run it")
	assert.Equal(t, int32(1), bCalls.Load(), "the final node must run exactly once")

	err = f.engine.Resume(bgAdmin(), id)
	assert.ErrorIs(t, err, instance.ErrNotPaused, "the completed run must not be resumable into a second execution")
}
