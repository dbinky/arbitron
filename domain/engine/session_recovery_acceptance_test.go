package engine_test

import (
	"context"
	"errors"
	"testing"
	"time"

	adaptprovider "github.com/arbitron/arbitron/adapter/provider"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConversationHandler_ResumePendingTurnRetainsAcceptedPolicyAndIdentityAtCommit(t *testing.T) {
	// The current resolver has no profiles: replay must restore only the policy
	// that was accepted, even after the profile has been removed or edited.
	r := newRRHarness(t, newFakeResolver(), true)
	in := recoveryIntent(t, r, "durable accepted message")
	in.Binding.AllowedTools = []string{"Read"}
	require.NoError(t, r.intents.Persist(context.Background(), in))
	f := newCkFixture()
	f.committer.apply = func(exec *instance.NodeExecution) error { return r.execs.Update(context.Background(), exec) }
	f.committer.finish = func(id uuid.UUID) { require.NoError(t, r.intents.Complete(context.Background(), id)) }
	r.h.(sessionCheckpointSetter).SetSessionCheckpoints(f.deps())
	var receipt engine.StepCompletion
	r.llm.streamCallFn = func(ctx context.Context, req engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		id, ok := engine.StepIdentityFromContext(ctx)
		require.True(t, ok)
		assert.Equal(t, in.InvocationID, id.InvocationID)
		assert.Equal(t, in.OperationID, id.OperationID)
		assert.Equal(t, in.Binding.Model, req.Model)
		assert.Equal(t, in.Binding.AllowedTools, req.ToolScope)
		assert.Equal(t, in.Message, req.Prompt)
		sink, ok := engine.StepCompletionSinkFromContext(ctx)
		require.True(t, ok)
		receipt = engine.StepCompletion{JobFence: engine.JobFenceRef{JobID: uuid.New(), RunnerID: "mac-a", Generation: 1}}
		require.NoError(t, sink.Record(receipt))
		return cannedStreamWithSession([]string{"committed reply"}, "sid-replayed")(ctx, req)
	}
	require.NoError(t, recoverer(t, r).ResumePendingTurn(context.Background(), in, nil))
	require.Len(t, f.committer.commits, 1)
	commit := f.committer.commits[0]
	assert.Equal(t, in.ID, commit.IntentID)
	assert.Equal(t, in.RequestID, commit.RequestID)
	assert.Equal(t, in.InvocationID, commit.InvocationID)
	assert.Equal(t, in.Binding, commit.AcceptedBinding)
	assert.Equal(t, []engine.StepCompletion{receipt}, commit.Completions)
	got, err := r.execs.GetByInstanceAndNode(context.Background(), r.id, in.NodeID)
	require.NoError(t, err)
	msgs := extractMessages(t, got.LLMConversation)
	assert.Equal(t, in.Message, msgs[len(msgs)-2]["content"])
	assert.Equal(t, "committed reply", msgs[len(msgs)-1]["content"])
	assert.NotEmpty(t, *got.SessionCheckpointRef)
	pending, err := r.intents.Pending(context.Background())
	require.NoError(t, err)
	assert.Empty(t, pending)
}

func TestConversationHandler_ResumePendingTurnAdoptedReceiptReachesCommit(t *testing.T) {
	r := newRRHarness(t, nil, true)
	in := recoveryIntent(t, r, "adopt once")
	require.NoError(t, r.intents.Persist(context.Background(), in))
	f := newCkFixture()
	f.committer.apply = func(exec *instance.NodeExecution) error { return r.execs.Update(context.Background(), exec) }
	f.committer.finish = func(id uuid.UUID) { require.NoError(t, r.intents.Complete(context.Background(), id)) }
	r.h.(sessionCheckpointSetter).SetSessionCheckpoints(f.deps())
	lease, err := r.leases.Acquire(context.Background(), in.LeaseKey, time.Minute)
	require.NoError(t, err)
	receipt := engine.StepCompletion{JobFence: engine.JobFenceRef{JobID: uuid.New(), RunnerID: "mac-b", Generation: 4}}
	adopted := &engine.AdoptedTurn{Response: "original remote output", SessionID: "sid-retained", Lease: lease,
		Identity: engine.TurnIdentityFromIntent(in), Completions: []engine.StepCompletion{receipt}}
	require.NoError(t, recoverer(t, r).ResumePendingTurn(engine.ContextWithRecoveredTurnLease(context.Background(), lease), in, adopted))
	assert.Empty(t, r.llm.getCapturedReqs())
	require.Len(t, f.committer.commits, 1)
	assert.Equal(t, adopted.Completions, f.committer.commits[0].Completions)
	assert.Equal(t, lease.Token, f.committer.commits[0].LeaseToken)
	assert.Equal(t, receipt.JobFence, f.exporter.reqs[0].JobFence)
	assert.Equal(t, "sid-retained", f.exporter.reqs[0].SessionID)
	got, err := r.execs.GetByInstanceAndNode(context.Background(), r.id, in.NodeID)
	require.NoError(t, err)
	msgs := extractMessages(t, got.LLMConversation)
	assert.Equal(t, "original remote output", msgs[len(msgs)-1]["content"])
}

func TestConversationHandler_ResumePendingTurnFailureRetainsDurableIntent(t *testing.T) {
	r := newRRHarness(t, nil, true)
	in := recoveryIntent(t, r, "keep queued")
	require.NoError(t, r.intents.Persist(context.Background(), in))
	r.llm.streamCallFn = func(context.Context, engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		return nil, errors.New("transport unavailable")
	}
	require.Error(t, recoverer(t, r).ResumePendingTurn(context.Background(), in, nil))
	pending, err := r.intents.Pending(context.Background())
	require.NoError(t, err)
	require.Len(t, pending, 1, "recovery errors do not silently drop the durable queue item")
	assert.Equal(t, in.ID, pending[0].ID)
	assert.Equal(t, in.Message, pending[0].Message)
}

type recoveryAcquireHook struct {
	engine.TurnLeaseStore
	afterAcquire func()
}

func (s recoveryAcquireHook) Acquire(ctx context.Context, key string, ttl time.Duration) (engine.TurnLease, error) {
	l, err := s.TurnLeaseStore.Acquire(ctx, key, ttl)
	if err == nil {
		s.afterAcquire()
	}
	return l, err
}

func TestConversationHandler_RecoverSessionRechecksWaitingStateUnderLease(t *testing.T) {
	r := newRRHarness(t, nil, true)
	pinExec(t, r, "mac-a")
	r.leases.TurnLeaseStore = recoveryAcquireHook{TurnLeaseStore: r.leases.TurnLeaseStore, afterAcquire: func() {
		r.inst.mu.Lock()
		defer r.inst.mu.Unlock()
		r.inst.instances[r.id].State = instance.StateCompleted
	}}
	require.NoError(t, recoverer(t, r).RecoverSession(systemCtx(r.id), r.id, "interact", engine.MoveReasonDrain, "mac-a"))
	assert.Empty(t, r.mover.reqs, "the pre-lease waiting read no longer authorizes a move")
}

func TestConversationHandler_ResumePendingTurnRejectsAnotherSessionOperation(t *testing.T) {
	for _, wrong := range []string{"node", "lease"} {
		t.Run(wrong, func(t *testing.T) {
			r := newRRHarness(t, nil, true)
			in := recoveryIntent(t, r, "not this session")
			if wrong == "node" {
				in.NodeID = "another-node"
			} else {
				in.LeaseKey = engine.RunLeaseKey(uuid.New())
			}
			require.NoError(t, r.intents.Persist(context.Background(), in))
			err := recoverer(t, r).ResumePendingTurn(context.Background(), in, nil)
			require.Error(t, err)
			assert.Empty(t, r.llm.getCapturedReqs())
			pending, err := r.intents.Pending(context.Background())
			require.NoError(t, err)
			require.Len(t, pending, 1)
			assert.Equal(t, in.ID, pending[0].ID)
		})
	}
}

func TestConversationHandler_RecoverSessionUsesCommittedBindingNotCurrentProfile(t *testing.T) {
	r := newRRHarness(t, newFakeResolver(), true)
	exec := pinExec(t, r, "mac-a")
	accepted, err := engine.CaptureAcceptedTurnBinding(provider.ResolvedBinding{
		Kind: provider.ProfileKindAgent, Provider: "claude-cli", Backend: "claude-code", Model: "accepted-model", AllowedTools: []string{"Read"},
	})
	require.NoError(t, err)
	exec.LLMConversation[engine.ConversationKeyAcceptedTurnBinding] = accepted
	require.NoError(t, r.execs.Update(context.Background(), exec))
	r.h.(interface {
		SetTurnBindingRestorer(engine.TurnBindingRestorer)
	}).SetTurnBindingRestorer(adaptprovider.NewTurnBindingRestorer(nil))
	require.NoError(t, recoverer(t, r).RecoverSession(systemCtx(r.id), r.id, "interact", engine.MoveReasonDrain, "mac-a"))
	require.Len(t, r.mover.reqs, 1)
	assert.Equal(t, accepted.Model, r.mover.reqs[0].Binding.Model)
	assert.Equal(t, accepted.AllowedTools, r.mover.reqs[0].Binding.AllowedTools)
	assert.Equal(t, accepted.Backend, r.mover.reqs[0].Binding.Backend)
}
