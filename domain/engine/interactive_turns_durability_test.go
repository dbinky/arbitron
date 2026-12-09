package engine_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *turnFixture) join() {
	f.t.Helper()
	require.True(f.t, f.handler.(detachedWaiter).WaitDetachedTurns(5*time.Second))
}

func assertNoTurnSuccess(t *testing.T, bus *probeBus, id uuid.UUID) {
	t.Helper()
	assert.Empty(t, bus.statusesAt("assistant"))
	assert.Empty(t, bus.eventsOfType(id, engine.EventTypeInteractiveEnded))
}

func TestAcceptedTurn_CompletionStoreErrorCannotPublishSuccess(t *testing.T) {
	for _, completed := range []bool{false, true} {
		for _, permanent := range []bool{false, true} {
			t.Run(map[bool]string{false: "reply", true: "completion"}[completed]+map[bool]string{false: "/once", true: "/permanent"}[permanent], func(t *testing.T) {
				f := newTurnFixture(t, true, true)
				f.store.completeErr = errors.New("completion storage unavailable")
				f.store.completeFailures = 1
				if permanent {
					f.store.completeFailures = -1
				}
				if completed {
					f.llm.streamCallFn = cannedSentinelStream("done", map[string]any{"summary": "durable"}, "s")
				} else {
					f.llm.streamCallFn = cannedStream([]string{"durable reply"}, 1, 1)
				}
				tr, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
				require.NoError(t, err)
				f.join()
				got, err := f.store.Get(convoCtx(), f.instanceID, tr.ID)
				require.NoError(t, err)
				assert.Equal(t, instance.TurnFailed, got.Status)
				assert.Equal(t, "INTERNAL_ERROR", got.ErrorCode)
				assert.Equal(t, []instance.TurnStatus{instance.TurnFailed}, f.bus.statusesAt("error"))
				assertNoTurnSuccess(t, f.bus, f.instanceID)
				exec, err := f.nodeExecs.GetByInstanceAndNode(convoCtx(), f.instanceID, "interact")
				require.NoError(t, err)
				msgs := extractMessages(t, exec.LLMConversation)
				require.Len(t, msgs, 4)
				assert.Equal(t, "assistant", msgs[3]["role"], "conversation persistence is independent of receipt persistence")
				if completed {
					inst, err := f.instances.Get(convoCtx(), f.instanceID)
					require.NoError(t, err)
					assert.Equal(t, instance.StateQueued, inst.State)
					assert.Equal(t, map[string]any{"summary": "durable"}, inst.Variables["interact"])
				} else if !permanent {
					f.llm.streamCallFn = cannedStream([]string{"retry"}, 1, 1)
					next, err := f.svc.SendMessageSync(convoCtx(), f.instanceID, "next")
					require.NoError(t, err, "guard released, one-shot storage fault recovered")
					require.NotNil(t, next.Reply)
					assert.Equal(t, "retry", *next.Reply)
				}
			})
		}
	}
}

func TestAcceptedTurn_FailureStoreErrorCannotPublishUnstoredFailure(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.store.failErr = errors.New("fail write unavailable")
	f.llm.streamCallFn = func(context.Context, engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		return nil, errors.New("provider unavailable")
	}
	tr, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hi")
	require.NoError(t, err)
	f.join()
	got, err := f.store.Get(convoCtx(), f.instanceID, tr.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnPending, got.Status)
	assert.Empty(t, f.bus.statusesAt("error"))
	assertNoTurnSuccess(t, f.bus, f.instanceID)
	f.llm.streamCallFn = cannedStream([]string{"legacy retry"}, 1, 1)
	require.NoError(t, f.handler.HandleMessage(convoCtx(), f.instanceID, "retry"), "storage outage must not strand the guard")
}

func TestSendMessageSync_StoreErrorReturnsErrorInsteadOfFabricatedResult(t *testing.T) {
	for _, failWrite := range []bool{false, true} {
		t.Run(map[bool]string{false: "failure receipt stored", true: "permanent outage"}[failWrite], func(t *testing.T) {
			f := newTurnFixture(t, true, false)
			f.store.completeErr = errors.New("complete write unavailable")
			f.store.completeFailures = -1
			if failWrite {
				f.store.failErr = errors.New("fail write unavailable")
			}
			f.llm.streamCallFn = cannedStream([]string{"persisted conversation"}, 1, 1)
			tr, err := f.svc.SendMessageSync(convoCtx(), f.instanceID, "hi")
			require.ErrorContains(t, err, "complete write unavailable")
			assert.NotEqual(t, instance.TurnCompleted, tr.Status)
			assert.Nil(t, tr.Reply)
			rows := f.store.all()
			require.Len(t, rows, 1)
			want := instance.TurnFailed
			if failWrite {
				want = instance.TurnPending
				assert.ErrorContains(t, err, "fail write unavailable")
			}
			assert.Equal(t, want, rows[0].Status)
			assertNoTurnSuccess(t, f.bus, f.instanceID)
			assert.Empty(t, f.bus.statusesAt("error"))
		})
	}
}

func TestAcceptedTurn_RestartRecoversUnstoredOutcome(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		t.Run(map[bool]string{false: "completed conversation", true: "shutdown"}[shutdown], func(t *testing.T) {
			f := newTurnFixture(t, true, true)
			f.store.completeErr = errors.New("disk offline")
			f.store.completeFailures = -1
			f.store.failErr = errors.New("disk offline")
			entered, release := make(chan struct{}, 1), make(chan struct{})
			if shutdown {
				f.llm.streamCallFn = blockingStream(entered, release, "never")
			} else {
				f.llm.streamCallFn = cannedStream([]string{"saved"}, 1, 1)
			}
			tr, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hi")
			require.NoError(t, err)
			if shutdown {
				<-entered
				f.stop()
				close(release)
			}
			f.join()
			got, err := f.store.Get(convoCtx(), f.instanceID, tr.ID)
			require.NoError(t, err)
			assert.Equal(t, instance.TurnPending, got.Status)
			assert.Empty(t, f.bus.statusesAt("error"))
			assertNoTurnSuccess(t, f.bus, f.instanceID)
			// Task 12's restart operation acts on the same pending row, not a guessed reply.
			f.store.failErr = nil
			code, msg := engine.ClassifyTurnFailure(context.Canceled)
			n, err := f.store.FailPending(convoCtx(), code, msg, time.Now().UTC())
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			recovered, err := f.svc.TurnResult(convoCtx(), f.instanceID, tr.ID)
			require.NoError(t, err)
			assert.Equal(t, instance.TurnFailed, recovered.Status)
			assert.Equal(t, "TURN_INTERRUPTED", recovered.ErrorCode)
		})
	}
}

func TestAcceptedTurn_CompletionReceiptFailureStillContinuesWorkflow(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.store.completeErr = errors.New("receipt offline")
	f.store.completeFailures = -1
	f.store.failErr = errors.New("receipt offline")
	f.llm.streamCallFn = cannedSentinelStream("done", map[string]any{"summary": "real downstream input"}, "s")
	f.mutateInstance(func(i *instance.Instance) {
		i.WorkflowSnapshot["nodes"] = append(i.WorkflowSnapshot["nodes"].([]any), map[string]any{"id": "sink", "type": "transform", "config": map[string]any{"operations": []any{map[string]any{"operation": "set", "variable": "observed", "value": "{{interact.summary}}"}}}})
		i.WorkflowSnapshot["edges"] = []any{map[string]any{"source": "interact", "target": "sink"}}
	})
	interactive := engine.NewInteractiveExecutor(f.instances, f.nodeExecs, streamSelector(f.llm), interactiveResolver(), newOwnerScopedFileReader(), f.bus, f.queue)
	eng := wireModelPins(engine.NewEngine(newMockWorkflowRepo(), f.instances, f.nodeExecs, newMockSnapshotRepo(), newMockUserRepo(), map[workflow.NodeType]engine.NodeExecutor{workflow.NodeTypeInteractiveLLM: interactive, workflow.NodeTypeTransform: engine.NewTransformExecutor()}, f.bus, f.queue, &mockQueueRepo{instRepo: f.instances}, ""))
	wakeErr := make(chan error, 1)
	f.queue.onNotify = func() {
		inst, err := f.instances.Get(convoCtx(), f.instanceID)
		if err != nil {
			wakeErr <- err
			return
		}
		if inst.State == instance.StateQueued {
			wakeErr <- eng.StartInstance(convoCtx(), f.instanceID)
		}
	}
	released := make(chan uuid.UUID, 1)
	f.handler.(pinReleaseSetter).SetPinCacheRelease(func(id uuid.UUID) { released <- id })
	tr, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "finish")
	require.NoError(t, err)
	f.join()
	select {
	case err := <-wakeErr:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("receipt failure suppressed workflow wake")
	}
	inst := waitForInstance(t, f.instances, f.instanceID, 5*time.Second, instance.StateCompleted)
	assert.Equal(t, "real downstream input", inst.Variables["observed"], "SINK: real executor consumes the completed session output")
	select {
	case id := <-released:
		assert.Equal(t, f.instanceID, id)
	default:
		t.Error("pins were not released")
	}
	got, err := f.store.Get(convoCtx(), f.instanceID, tr.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnPending, got.Status)
	assertNoTurnSuccess(t, f.bus, f.instanceID)
}

func TestAcceptedTurn_GroupReceiptFailureStillContinuesParent(t *testing.T) {
	g := newGroupConvoFixture(t, true, true)
	store := newMemTurnRepo()
	store.completeErr = errors.New("receipt offline")
	store.completeFailures = -1
	store.failErr = errors.New("receipt offline")
	// Real group completer durably ends the exact attempt and conditionally wakes its parent.
	bridge := engine.NewGroupResolutionBridge(g.groups, g.instances, g.nodeExecs, groupResolverResolver(), &fakeStreamSelector{chatProv: g.chat, agentProv: g.agent}, newOwnerScopedFileReader(), &recordingNotifier{}, g.bus, &fakeNodeWaker{instances: g.instances}, g.queue, groupResolverTimeout)
	g.handler.(groupResolutionSetter).SetGroupResolution(g.groups, bridge)
	g.handler.(turnStoreSetter).SetTurnStore(store)
	svc := g.handler.(engine.InteractiveTurnService)
	life, stop := context.WithCancel(context.Background())
	defer stop()
	svc.SetLifetimeContext(life)
	g.agent.streamCallFn = cannedSentinelStream("resolved", map[string]any{"summary": "resolved"}, "s")
	tr, err := svc.AcceptMessage(convoCtx(), g.parentID, "finish")
	require.NoError(t, err)
	require.True(t, g.handler.(detachedWaiter).WaitDetachedTurns(5*time.Second))
	run, err := g.groups.GetByParentNode(convoCtx(), g.parentID, "g1")
	require.NoError(t, err)
	require.Len(t, run.Gather.Attempts, 1)
	assert.NotNil(t, run.Gather.Attempts[0].EndedAt)
	assert.Equal(t, instance.StateQueued, g.parent().State, "SINK: real bridge wakes parent despite receipt outage")
	assert.False(t, engine.IsOpenGroupResolutionSession(g.exec(g.sessionRow).LLMConversation))
	stored, err := store.Get(convoCtx(), g.parentID, tr.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnPending, stored.Status)
	assert.Empty(t, g.bus.eventsOfType(g.parentID, engine.EventTypeInteractiveEnded))
	assert.Empty(t, g.bus.eventsOfType(g.parentID, engine.EventTypeInteractiveError))
	_, err = g.handler.EndSession(convoCtx(), g.parentID)
	assert.ErrorIs(t, err, instance.ErrNotInteractiveWait, "durable completion cannot run twice")
	again, err := g.groups.GetByParentNode(convoCtx(), g.parentID, "g1")
	require.NoError(t, err)
	assert.Equal(t, run.Gather.Attempts, again.Gather.Attempts)
}
