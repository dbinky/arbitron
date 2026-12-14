package engine_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// G-6: History's node-type dispatch (`node.Type == NodeTypeParallelGroup`).
// A parallel_group node with a conflict-resolution session serves that
// session; any other non-interactive node is refused as not interactive, not
// probed for a group session. Negating the group test fails both.

func historySnapshot(t *testing.T) map[string]any {
	t.Helper()
	wf := workflow.Workflow{Name: "test-wf", Nodes: []workflow.Node{
		{ID: "interact", Type: workflow.NodeTypeInteractiveLLM, Entrypoint: true},
		{ID: "grp", Type: workflow.NodeTypeParallelGroup},
		{ID: "step", Type: workflow.NodeTypeScript},
	}}
	raw, err := json.Marshal(wf)
	require.NoError(t, err)
	var snap map[string]any
	require.NoError(t, json.Unmarshal(raw, &snap))
	return snap
}

func resolutionConversation() map[string]any {
	return map[string]any{
		engine.ConversationKeyKind:       engine.ConversationKindGroupResolution,
		engine.ConversationKeyGroupRunID: uuid.New().String(),
		engine.ConversationKeyMergeIndex: float64(0),
		engine.ConversationKeyAttempt:    float64(1),
		"messages":                       []any{map[string]any{"role": "assistant", "content": "resolve?"}},
	}
}

func TestHistory_ParallelGroupServesItsResolutionSession(t *testing.T) {
	f := newTurnFixture(t, true, true)
	snap := historySnapshot(t)
	f.mutateInstance(func(i *instance.Instance) {
		i.WorkflowSnapshot = snap
		node := "grp"
		i.CurrentNodeID = &node
	})
	conv := resolutionConversation()
	require.NoError(t, f.nodeExecs.Create(context.Background(), &instance.NodeExecution{
		ID: uuid.New(), InstanceID: f.instanceID, NodeID: "grp", Attempt: 1, LLMConversation: conv,
	}))

	h, err := f.svc.History(convoCtx(), f.instanceID)
	require.NoError(t, err)
	assert.Equal(t, "grp", h.NodeID)
	assert.Equal(t, engine.ConversationKindGroupResolution, h.Conversation[engine.ConversationKeyKind])
}

func TestHistory_NonInteractiveNodeIsRefusedAsNotInteractive(t *testing.T) {
	f := newTurnFixture(t, true, true)
	snap := historySnapshot(t)
	f.mutateInstance(func(i *instance.Instance) {
		i.WorkflowSnapshot = snap
		node := "step"
		i.CurrentNodeID = &node
	})
	// Even a resolution-shaped record on a script node is not a session.
	require.NoError(t, f.nodeExecs.Create(context.Background(), &instance.NodeExecution{
		ID: uuid.New(), InstanceID: f.instanceID, NodeID: "step", Attempt: 1, LLMConversation: resolutionConversation(),
	}))

	_, err := f.svc.History(convoCtx(), f.instanceID)
	require.ErrorIs(t, err, instance.ErrNotInteractiveWait)
	assert.Contains(t, err.Error(), "is not interactive (type: script)")
}

func TestHistory_EmptyCurrentNodeIsNotInteractiveWait(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.mutateInstance(func(i *instance.Instance) { empty := ""; i.CurrentNodeID = &empty })
	_, err := f.svc.History(convoCtx(), f.instanceID)
	assert.ErrorIs(t, err, instance.ErrNotInteractiveWait)
}
