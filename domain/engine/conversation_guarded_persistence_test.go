package engine_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// guardedFixture is the standard waiting interactive run with the guarded
// completer installed, plus the pre-turn snapshot of the session record.
type guardedFixture struct {
	t         *testing.T
	instances *mockInstanceRepo
	nodes     *mockNodeExecutionRepo
	llm       *mockStreamingChatProvider
	bus       *mockEventBus
	queue     *mockQueueManager
	handler   engine.ConversationHandler
	completer *guardedCompleter
	id        uuid.UUID
	preTurn   instance.NodeExecution
}

func newGuardedFixture(t *testing.T) *guardedFixture {
	t.Helper()
	instRepo, nodeRepo, llm, bus, queue, id := conversationTestSetup(t)
	h, c := newGuardedConversationHandlerWith(instRepo, nodeRepo, streamSelector(llm), interactiveResolver(), bus, queue)
	f := &guardedFixture{t: t, instances: instRepo, nodes: nodeRepo, llm: llm, bus: bus, queue: queue, handler: h, completer: c, id: id}
	f.preTurn = f.stored()
	return f
}

func (f *guardedFixture) stored() instance.NodeExecution {
	f.t.Helper()
	got, err := f.nodes.GetByInstanceAndNode(context.Background(), f.id, "interact")
	require.NoError(f.t, err)
	return *got
}

func (f *guardedFixture) run() *instance.Instance {
	f.t.Helper()
	got, err := f.instances.Get(context.Background(), f.id)
	require.NoError(f.t, err)
	return got
}

// pauseDuringTurn lands an operator pause after the provider streamed and
// before the turn's durable write, which is where the race lives.
func (f *guardedFixture) pauseDuringTurn() {
	f.completer.beforeGuard = func() {
		require.NoError(f.t, f.instances.UpdateState(context.Background(), f.id, instance.StatePaused))
	}
}

func (f *guardedFixture) resume() {
	f.t.Helper()
	f.completer.beforeGuard = nil
	require.NoError(f.t, f.instances.UpdateState(context.Background(), f.id, instance.StateWaiting))
}

// assertNothingPersisted is the contract of a refused guard or failed write:
// the session record and the run are exactly as before the turn, and nothing
// was announced or woken.
func (f *guardedFixture) assertNothingPersisted(wantState instance.State) {
	f.t.Helper()
	after := f.stored()
	assert.Nil(f.t, after.Output, "the refused output must not be stored on the session record")
	assert.Equal(f.t, f.preTurn.LLMConversation, after.LLMConversation, "the pre-turn history must be intact")
	run := f.run()
	assert.Equal(f.t, wantState, run.State)
	assert.Empty(f.t, run.Variables, "no variables are written for a refused completion")
	assert.Empty(f.t, f.bus.eventsOfType(f.id, engine.EventTypeInteractiveEnded), "no success event")
	for _, e := range f.bus.eventsOfType(f.id, engine.EventTypeInteractiveMessage) {
		if d, ok := e.Data.(map[string]any); ok {
			assert.NotEqual(f.t, "assistant", d["role"], "the refused reply must not be announced")
		}
	}
	assert.Zero(f.t, f.queue.notifyCalls, "no queue wake")
}

func TestGuardedPersistence_RefusedCompletionLeavesEverythingUnchanged(t *testing.T) {
	f := newGuardedFixture(t)
	f.llm.streamCallFn = cannedSentinelStream("done\n", map[string]any{"summary": "late"}, "s-late")
	f.pauseDuringTurn()

	err := f.handler.HandleMessage(convoCtx(), f.id, "finish")

	require.ErrorIs(t, err, instance.ErrNotInteractiveWait)
	f.assertNothingPersisted(instance.StatePaused)
	completes, _, refusals := f.completer.counts()
	assert.Zero(t, completes)
	assert.Equal(t, 1, refusals)
}

// Owner decision G-37: a pause lets an in-flight turn finish and record its
// reply. A non-completing reply that lands after the pause is stored in the
// session's history and the run stays paused, with no wake.
func TestGuardedPersistence_PausedNonCompletingReplyIsRecorded(t *testing.T) {
	f := newGuardedFixture(t)
	f.llm.streamCallFn = cannedStreamWithSession([]string{"a late reply"}, "s-late")
	f.pauseDuringTurn()

	err := f.handler.HandleMessage(convoCtx(), f.id, "hello")

	require.NoError(t, err)
	assert.Contains(t, fmt.Sprint(f.stored().LLMConversation), "a late reply", "the finished reply is in the session history")
	run := f.run()
	assert.Equal(t, instance.StatePaused, run.State)
	assert.Empty(t, run.Variables)
	assert.Zero(t, f.queue.notifyCalls, "a recorded reply never wakes a paused run")
	_, persists, refusals := f.completer.counts()
	assert.Equal(t, 1, persists)
	assert.Zero(t, refusals)
}

// A cancel that lands during the turn still refuses the reply.
func TestGuardedPersistence_CancelledNonCompletingReplyLeavesHistoryUnchanged(t *testing.T) {
	f := newGuardedFixture(t)
	f.llm.streamCallFn = cannedStreamWithSession([]string{"a late reply"}, "s-late")
	f.completer.beforeGuard = func() {
		require.NoError(t, f.instances.UpdateState(context.Background(), f.id, instance.StateCancelled))
	}

	err := f.handler.HandleMessage(convoCtx(), f.id, "hello")

	require.ErrorIs(t, err, instance.ErrNotInteractiveWait)
	f.assertNothingPersisted(instance.StateCancelled)
	_, persists, refusals := f.completer.counts()
	assert.Zero(t, persists)
	assert.Equal(t, 1, refusals)
}

func TestGuardedPersistence_WriteFailureLeavesEverythingUnchanged(t *testing.T) {
	boom := errors.New("storage unavailable")
	t.Run("completion", func(t *testing.T) {
		f := newGuardedFixture(t)
		f.llm.streamCallFn = cannedSentinelStream("", map[string]any{"summary": "late"}, "s")
		f.completer.completeErr = boom
		err := f.handler.HandleMessage(convoCtx(), f.id, "finish")
		require.ErrorIs(t, err, boom)
		f.assertNothingPersisted(instance.StateWaiting)
	})
	t.Run("reply", func(t *testing.T) {
		f := newGuardedFixture(t)
		f.llm.streamCallFn = cannedStreamWithSession([]string{"reply"}, "s")
		f.completer.persistErr = boom
		err := f.handler.HandleMessage(convoCtx(), f.id, "hello")
		require.ErrorIs(t, err, boom)
		f.assertNothingPersisted(instance.StateWaiting)
	})
	t.Run("end session", func(t *testing.T) {
		f := newGuardedFixture(t)
		f.completer.completeErr = boom
		_, err := f.handler.EndSession(convoCtx(), f.id)
		require.ErrorIs(t, err, boom)
		f.assertNothingPersisted(instance.StateWaiting)
	})
}

// The EndSession output is written WITH the completion: a pause that wins the
// race leaves the session without even the empty-object output.
func TestGuardedPersistence_RefusedEndSessionStoresNothing(t *testing.T) {
	f := newGuardedFixture(t)
	f.pauseDuringTurn()

	out, err := f.handler.EndSession(convoCtx(), f.id)

	require.ErrorIs(t, err, instance.ErrNotInteractiveWait)
	assert.Nil(t, out)
	f.assertNothingPersisted(instance.StatePaused)
}

// A refused late completion, a resume, then EndSession: downstream sees the
// pre-turn (empty) output, never the output the operator was told was refused.
func TestGuardedPersistence_ResumeThenEndSessionNeverSurfacesRefusedOutput(t *testing.T) {
	f := newGuardedFixture(t)
	f.llm.streamCallFn = cannedSentinelStream("done\n", map[string]any{"summary": "late"}, "s-late")
	f.pauseDuringTurn()
	require.ErrorIs(t, f.handler.HandleMessage(convoCtx(), f.id, "finish"), instance.ErrNotInteractiveWait)
	f.resume()

	out, err := f.handler.EndSession(convoCtx(), f.id)

	require.NoError(t, err)
	assert.Equal(t, map[string]any{}, out, "EndSession reports the pre-turn output, not the refused one")
	run := f.run()
	assert.Equal(t, instance.StateQueued, run.State, "the resumed session ended normally")
	assert.Equal(t, map[string]any{}, run.Variables["interact"], "downstream receives the empty output")
	stored := f.stored()
	assert.Equal(t, map[string]any{}, stored.Output)
	assert.NotContains(t, stored.LLMConversation, "late")
	assert.Equal(t, f.preTurn.LLMConversation, stored.LLMConversation)
	assert.Len(t, f.bus.eventsOfType(f.id, engine.EventTypeInteractiveEnded), 1)
}

// The happy paths still write the record, variables and queue transition
// together through the guarded completer, and wake the queue once.
func TestGuardedPersistence_AcceptedWritesGoThroughTheCompleter(t *testing.T) {
	t.Run("completion", func(t *testing.T) {
		f := newGuardedFixture(t)
		f.llm.streamCallFn = cannedSentinelStream("done\n", map[string]any{"summary": "ok"}, "s")
		require.NoError(t, f.handler.HandleMessage(convoCtx(), f.id, "finish"))
		completes, persists, _ := f.completer.counts()
		assert.Equal(t, 1, completes)
		assert.Zero(t, persists)
		assert.Equal(t, map[string]any{"summary": "ok"}, f.stored().Output)
		assert.Equal(t, map[string]any{"summary": "ok"}, f.run().Variables["interact"])
		assert.Equal(t, instance.StateQueued, f.run().State)
		assert.Equal(t, 1, f.queue.notifyCalls)
	})
	t.Run("reply", func(t *testing.T) {
		f := newGuardedFixture(t)
		f.llm.streamCallFn = cannedStreamWithSession([]string{"hi"}, "s")
		require.NoError(t, f.handler.HandleMessage(convoCtx(), f.id, "hello"))
		_, persists, _ := f.completer.counts()
		assert.Equal(t, 1, persists)
		assert.NotEqual(t, f.preTurn.LLMConversation, f.stored().LLMConversation)
		assert.Equal(t, instance.StateWaiting, f.run().State)
	})
	t.Run("end session", func(t *testing.T) {
		f := newGuardedFixture(t)
		_, err := f.handler.EndSession(convoCtx(), f.id)
		require.NoError(t, err)
		completes, _, _ := f.completer.counts()
		assert.Equal(t, 1, completes)
		assert.Equal(t, map[string]any{}, f.stored().Output)
	})
}

// With no completer installed an ordinary turn fails explicitly, before it
// writes, announces or wakes anything. There is no unguarded fallback.
func TestGuardedPersistence_MissingCompleterFailsExplicitly(t *testing.T) {
	setup := func(t *testing.T) *guardedFixture {
		t.Helper()
		instRepo, nodeRepo, llm, bus, queue, id := conversationTestSetup(t)
		h := engine.NewConversationHandler(instRepo, nodeRepo, streamSelector(llm), interactiveResolver(), bus, queue)
		f := &guardedFixture{t: t, instances: instRepo, nodes: nodeRepo, llm: llm, bus: bus, queue: queue, handler: h, id: id}
		f.preTurn = f.stored()
		return f
	}
	t.Run("completion", func(t *testing.T) {
		f := setup(t)
		f.llm.streamCallFn = cannedSentinelStream("", map[string]any{"summary": "x"}, "s")
		require.ErrorIs(t, f.handler.HandleMessage(convoCtx(), f.id, "finish"), engine.ErrWaitCompleterMissing)
		f.assertNothingPersisted(instance.StateWaiting)
	})
	t.Run("reply", func(t *testing.T) {
		f := setup(t)
		f.llm.streamCallFn = cannedStreamWithSession([]string{"reply"}, "s")
		require.ErrorIs(t, f.handler.HandleMessage(convoCtx(), f.id, "hello"), engine.ErrWaitCompleterMissing)
		f.assertNothingPersisted(instance.StateWaiting)
	})
	t.Run("end session", func(t *testing.T) {
		f := setup(t)
		_, err := f.handler.EndSession(convoCtx(), f.id)
		require.ErrorIs(t, err, engine.ErrWaitCompleterMissing)
		f.assertNothingPersisted(instance.StateWaiting)
	})
}

func TestGuardedPersistence_NilCompleterIsRejectedAtInstall(t *testing.T) {
	instRepo, nodeRepo, llm, bus, queue, _ := conversationTestSetup(t)
	h := engine.NewConversationHandler(instRepo, nodeRepo, streamSelector(llm), interactiveResolver(), bus, queue)
	assert.Panics(t, func() {
		h.(interface {
			SetWaitCompleter(instance.InteractiveWaitCompleter)
		}).SetWaitCompleter(nil)
	})
}

// A refused completion of an ACCEPTED turn is a stored failure with the
// not-waiting code: the receipt is failed, no success is announced and the
// queue is not woken.
func TestGuardedPersistence_AcceptedTurnRefusalStoresFailedReceiptOnly(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.llm.streamCallFn = cannedSentinelStream("done\n", map[string]any{"summary": "late"}, "s")
	f.completer.beforeGuard = func() {
		require.NoError(t, f.instances.UpdateState(context.Background(), f.instanceID, instance.StatePaused))
	}

	turn, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "finish")
	require.NoError(t, err)
	failed := f.waitStatus(turn.ID, instance.TurnFailed)

	assert.Equal(t, "NOT_INTERACTIVE_WAIT", failed.ErrorCode)
	assert.Nil(t, failed.Output, "the refused output is not on the receipt")
	assert.False(t, failed.SessionCompleted)
	assert.Empty(t, f.bus.statusesAt("ended"), "no success event")
	assert.Empty(t, f.bus.statusesAt("assistant"), "the refused reply is not announced")
	assert.Zero(t, f.queue.notifyCalls, "no queue wake")
	stored, err := f.nodeExecs.GetByInstanceAndNode(context.Background(), f.instanceID, "interact")
	require.NoError(t, err)
	assert.Nil(t, stored.Output)
}
