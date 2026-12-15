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

func recoverer(t *testing.T, r *rrHarness) engine.SessionRecoverer {
	t.Helper()
	rec, ok := r.h.(engine.SessionRecoverer)
	require.True(t, ok, "the conversation handler implements SessionRecoverer")
	return rec
}

func pinExec(t *testing.T, r *rrHarness, pin string) *instance.NodeExecution {
	t.Helper()
	exec, err := r.execs.GetByInstanceAndNode(context.Background(), r.id, "interact")
	require.NoError(t, err)
	exec.SessionPinRunner = &pin
	exec.SessionGeneration = 1
	accepted, err := engine.CaptureAcceptedTurnBinding(provider.ResolvedBinding{
		Kind: provider.ProfileKindChat, Provider: "claude-cli", Model: interactiveChatModel,
	})
	require.NoError(t, err)
	exec.LLMConversation[engine.ConversationKeyAcceptedTurnBinding] = accepted
	r.h.(interface {
		SetTurnBindingRestorer(engine.TurnBindingRestorer)
	}).SetTurnBindingRestorer(adaptprovider.NewTurnBindingRestorer(nil))
	require.NoError(t, r.execs.Update(context.Background(), exec))
	return exec
}

func recoveryIntent(t *testing.T, r *rrHarness, message string) engine.TurnIntent {
	t.Helper()
	accepted, err := engine.CaptureAcceptedTurnBinding(provider.ResolvedBinding{
		Kind: provider.ProfileKindChat, Provider: "claude-cli", Model: interactiveChatModel,
	})
	require.NoError(t, err)
	r.h.(interface {
		SetTurnBindingRestorer(engine.TurnBindingRestorer)
	}).SetTurnBindingRestorer(adaptprovider.NewTurnBindingRestorer(nil))
	return engine.TurnIntent{ID: uuid.New(), RequestID: uuid.New(), InvocationID: uuid.New(),
		LeaseKey: engine.RunLeaseKey(r.id), RunID: r.id, NodeID: "interact", TurnIndex: 2,
		Kind: engine.TurnIntentMessage, Message: message, SessionGeneration: 1,
		OperationID: "turn/2", Binding: accepted, Model: accepted.Model, CreatedAt: time.Now()}
}

func systemCtx(runID uuid.UUID) context.Context {
	return engine.ContextWithStepIdentity(context.Background(), engine.StepIdentity{RunID: runID, NodeID: "interact",
		InvocationID: uuid.New(), OperationID: "session-move", Kind: engine.OperationTurn, Attempt: 1})
}

func TestConversationHandler_RecoverSessionIdleMovesWithoutUserMessage(t *testing.T) {
	r := newRRHarness(t, nil, true)
	exec := pinExec(t, r, "mac-a")
	ctx := systemCtx(r.id)
	require.NoError(t, recoverer(t, r).RecoverSession(ctx, r.id, "interact", engine.MoveReasonRunnerLost, "mac-a"))
	require.Len(t, r.mover.reqs, 1)
	req := r.mover.reqs[0]
	assert.Equal(t, engine.MoveReasonRunnerLost, req.Reason)
	assert.Equal(t, "mac-a", req.From)
	assert.Equal(t, exec.ID, req.ExecutionID)
	assert.Equal(t, 1, req.TurnIndex, "the last committed user turn")
	id, _ := engine.StepIdentityFromContext(ctx)
	assert.Equal(t, id.InvocationID, req.InvocationID)
	assert.Empty(t, r.llm.getCapturedReqs(), "recovery needs no new user message and sends nothing")
	assert.Equal(t, 1, r.leases.acquires)
	_, err := r.leases.Acquire(context.Background(), engine.RunLeaseKey(r.id), time.Minute)
	assert.NoError(t, err, "lease released after the move")
}

func TestConversationHandler_RecoverSessionBusyDefersToTurnBoundary(t *testing.T) {
	r := newRRHarness(t, nil, true)
	pinExec(t, r, "mac-a")
	held, err := r.leases.Acquire(context.Background(), engine.RunLeaseKey(r.id), time.Minute)
	require.NoError(t, err)
	err = recoverer(t, r).RecoverSession(systemCtx(r.id), r.id, "interact", engine.MoveReasonDrain, "mac-a")
	assert.ErrorIs(t, err, instance.ErrInteractiveTurnInProgress)
	assert.Empty(t, r.mover.reqs)
	require.NoError(t, r.leases.Release(context.Background(), held))
	require.NoError(t, recoverer(t, r).RecoverSession(systemCtx(r.id), r.id, "interact", engine.MoveReasonDrain, "mac-a"))
	assert.Len(t, r.mover.reqs, 1)
}

func TestConversationHandler_RecoverSessionStaleIsNoOp(t *testing.T) {
	r := newRRHarness(t, nil, true)
	pinExec(t, r, "mac-b")
	require.NoError(t, recoverer(t, r).RecoverSession(systemCtx(r.id), r.id, "interact", engine.MoveReasonExhausted, "mac-a"))
	assert.Empty(t, r.mover.reqs)
	r.inst.mu.Lock()
	r.inst.instances[r.id].State = instance.StateCompleted
	r.inst.mu.Unlock()
	require.NoError(t, recoverer(t, r).RecoverSession(systemCtx(r.id), r.id, "interact", engine.MoveReasonExhausted, "mac-b"))
	assert.Empty(t, r.mover.reqs)
}

func TestConversationHandler_RecoverSessionRefusesLoadReason(t *testing.T) {
	r := newRRHarness(t, nil, true)
	pinExec(t, r, "mac-a")
	err := recoverer(t, r).RecoverSession(systemCtx(r.id), r.id, "interact", "load", "mac-a")
	assert.ErrorIs(t, err, engine.ErrSessionMoveNotAllowed)
	assert.Empty(t, r.mover.reqs)
}

func TestConversationHandler_RecoverSessionNoTargetSurfacesWait(t *testing.T) {
	r := newRRHarness(t, nil, true)
	pinExec(t, r, "mac-a")
	r.mover.errs = []error{&engine.SessionWaitError{Kind: "capacity", Group: "anthropic_subscription:anthropic", Model: "m"}}
	err := recoverer(t, r).RecoverSession(systemCtx(r.id), r.id, "interact", engine.MoveReasonExhausted, "mac-a")
	var wait *engine.SessionWaitError
	require.True(t, errors.As(err, &wait))
	assert.Equal(t, "anthropic_subscription:anthropic", wait.Group)
}

func TestConversationHandler_ResumePendingTurnResendsExactMessageReusingIntent(t *testing.T) {
	r := newRRHarness(t, nil, true)
	in := recoveryIntent(t, r, "the exact durable message")
	require.NoError(t, r.intents.Persist(context.Background(), in))
	r.llm.streamCallFn = cannedStreamWithSession([]string{"reply"}, "sid-2")
	require.NoError(t, recoverer(t, r).ResumePendingTurn(context.Background(), in, nil))
	reqs := r.llm.getCapturedReqs()
	require.Len(t, reqs, 1)
	assert.Equal(t, "the exact durable message", reqs[0].Prompt)
	r.intents.mu.Lock()
	assert.Len(t, r.intents.byID, 1)
	assert.NotNil(t, r.intents.byID[in.ID].CompletedAt)
	r.intents.mu.Unlock()
	exec, err := r.execs.GetByInstanceAndNode(context.Background(), r.id, "interact")
	require.NoError(t, err)
	msgs := extractMessages(t, exec.LLMConversation)
	assert.Equal(t, "the exact durable message", msgs[len(msgs)-2]["content"])
	assert.Equal(t, "reply", msgs[len(msgs)-1]["content"])
}

func TestConversationHandler_ResumePendingTurnCommitsAdoptedOutputWithoutDispatch(t *testing.T) {
	r := newRRHarness(t, nil, true)
	in := recoveryIntent(t, r, "hello again")
	require.NoError(t, r.intents.Persist(context.Background(), in))
	require.NoError(t, recoverer(t, r).ResumePendingTurn(context.Background(), in, &engine.AdoptedTurn{Response: "adopted reply", SessionID: "sid-live",
		Completions: []engine.StepCompletion{{JobFence: engine.JobFenceRef{JobID: uuid.New(), RunnerID: "mac-b", Generation: 2}}}}))
	assert.Empty(t, r.llm.getCapturedReqs())
	exec, err := r.execs.GetByInstanceAndNode(context.Background(), r.id, "interact")
	require.NoError(t, err)
	msgs := extractMessages(t, exec.LLMConversation)
	assert.Equal(t, "adopted reply", msgs[len(msgs)-1]["content"])
	assert.Equal(t, "sid-live", exec.LLMConversation["sessionId"])
}

func TestConversationHandler_ResumePendingTurnNotWaitingReportsState(t *testing.T) {
	r := newRRHarness(t, nil, true)
	r.inst.mu.Lock()
	r.inst.instances[r.id].State = instance.StateCancelled
	r.inst.mu.Unlock()
	in := engine.TurnIntent{ID: uuid.New(), LeaseKey: engine.RunLeaseKey(r.id), RunID: r.id, NodeID: "interact", Kind: engine.TurnIntentMessage, Message: "x"}
	err := recoverer(t, r).ResumePendingTurn(context.Background(), in, nil)
	assert.ErrorIs(t, err, instance.ErrNotInteractiveWait)
}

func TestConversationHandler_ResumePendingTurnRejectsFirstTurnIntent(t *testing.T) {
	r := newRRHarness(t, nil, true)
	in := engine.TurnIntent{ID: uuid.New(), RunID: r.id, NodeID: "interact", Kind: engine.TurnIntentFirst}
	err := recoverer(t, r).ResumePendingTurn(context.Background(), in, nil)
	assert.Error(t, err)
	assert.Empty(t, r.llm.getCapturedReqs())
}

func TestSessionRecovery_AdoptedTurnRequiresExactBundleAndWorkspaceReceipts(t *testing.T) {
	r := newRRHarness(t, nil, true)
	in := recoveryIntent(t, r, "hello again")
	require.NoError(t, r.intents.Persist(context.Background(), in))
	err := recoverer(t, r).ResumePendingTurn(context.Background(), in, &engine.AdoptedTurn{Response: "text only", SessionID: "sid"})
	require.ErrorIs(t, err, engine.ErrAdoptedTurnIncomplete)
	assert.Empty(t, r.llm.getCapturedReqs())
	r.intents.mu.Lock()
	assert.Nil(t, r.intents.byID[in.ID].CompletedAt)
	r.intents.mu.Unlock()
}

func TestConversationHandler_ResumePendingTurnReusesRecoveredLeaseWithoutAcquire(t *testing.T) {
	r := newRRHarness(t, nil, true)
	recovered, err := r.leases.Acquire(context.Background(), engine.RunLeaseKey(r.id), time.Minute)
	require.NoError(t, err)
	acquires := r.leases.acquires
	in := recoveryIntent(t, r, "m")
	require.NoError(t, r.intents.Persist(context.Background(), in))
	r.llm.streamCallFn = cannedStreamWithSession([]string{"reply"}, "sid-2")
	require.NoError(t, recoverer(t, r).ResumePendingTurn(engine.ContextWithRecoveredTurnLease(context.Background(), recovered), in, nil))
	assert.Equal(t, acquires, r.leases.acquires)
	_, err = r.leases.Acquire(context.Background(), engine.RunLeaseKey(r.id), time.Minute)
	assert.NoError(t, err)
}

func TestTurnLeaseFromContext_SeesRecoveredLease(t *testing.T) {
	l := engine.TurnLease{Key: "run:test", Token: uuid.New(), Generation: 2}
	ctx := engine.ContextWithRecoveredTurnLease(context.Background(), l)
	got, ok := engine.TurnLeaseFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, l, got)
	held := engine.TurnLease{Key: l.Key, Token: uuid.New(), Generation: 3}
	got, ok = engine.TurnLeaseFromContext(engine.ContextWithTurnLease(ctx, held))
	require.True(t, ok)
	assert.Equal(t, held, got)
	_, ok = engine.TurnLeaseFromContext(engine.ContextWithRecoveredTurnLease(context.Background(), engine.TurnLease{}))
	assert.False(t, ok)
}

// Without a durable lease store, the in-process turn guard is the only thing
// that keeps a recovery move off a session whose turn is streaming.
func TestConversationHandler_RecoverSessionWithoutLeaseStoreRefusesWhileATurnStreams(t *testing.T) {
	instRepo, nodeExecRepo, llm, bus, queueMgr, id := conversationTestSetup(t)
	h := newGuardedConversationHandler(instRepo, nodeExecRepo, streamSelector(llm), interactiveResolver(), bus, queueMgr)
	mover := &rrMover{store: engine.NewMemoryTurnLeaseStore()}
	h.(interface {
		SetSessionMover(engine.SessionMover, int)
	}).SetSessionMover(mover, 2)
	started, release := make(chan struct{}), make(chan struct{})
	llm.streamCallFn = func(ctx context.Context, _ engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		close(started)
		ch := make(chan engine.ChatChunk)
		go func() {
			defer close(ch)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}()
		return ch, nil
	}
	done := make(chan error, 1)
	go func() { done <- h.HandleMessage(convoCtx(), id, "long turn") }()
	<-started
	err := h.(engine.SessionRecoverer).RecoverSession(systemCtx(id), id, "interact", engine.MoveReasonDrain, "mac-a")
	assert.ErrorIs(t, err, instance.ErrInteractiveTurnInProgress)
	assert.Empty(t, mover.reqs, "no move while the turn streams")
	close(release)
	<-done
}
