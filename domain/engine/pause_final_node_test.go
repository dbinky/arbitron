package engine_test

import (
	"context"
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/variable"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pause that lands while the FINAL node is in flight must survive that
// node's completion. The run loop only re-reads the state at the top of an
// iteration, and after the last node there is no next iteration: without a
// check before the terminal write the pause is silently swallowed and the run
// completes. Shutdown makes the observation deterministic instead of racing
// the run goroutine.
func TestEngine_PauseDuringFinalNodeStaysPaused(t *testing.T) {
	f := newTestFixtures()
	f.workflowRepo.add(&workflow.Workflow{
		Name: "pause-final-wf",
		Nodes: []workflow.Node{
			{ID: "A", Type: workflow.NodeTypeScript, Entrypoint: true},
			{ID: "B", Type: workflow.NodeTypeScript},
		},
		Edges: []workflow.Edge{{Source: "A", Target: "B"}},
	})

	bStarted := make(chan struct{})
	bDone := make(chan struct{})
	f.executor.onNode("B", func(ctx context.Context, _ workflow.Node, _ *variable.VariableStore) (*engine.NodeResult, error) {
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
	assert.Equal(t, instance.StatePaused, inst.State,
		"a pause that lands during the final node must not be overwritten by completion")
}
