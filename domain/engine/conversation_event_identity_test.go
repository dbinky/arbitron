package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The producer must use the accepted operation, not the preceding conversation
// turn: end and abandon have their own request IDs, and recovery can advance
// the held generation before the completion event is published.
func assertEndedTurnIdentity(t *testing.T, bus *mockEventBus, runID uuid.UUID, intent engine.TurnIntent, generation int64, reason string) map[string]any {
	t.Helper()
	events := bus.eventsOfType(runID, engine.EventTypeInteractiveEnded)
	require.Len(t, events, 1)
	require.False(t, events[0].Timestamp.IsZero())
	data := events[0].Data.(map[string]any)
	want := engine.TurnIdentityFromIntent(intent)
	want.Generation = generation
	require.NoError(t, want.Validate())
	raw, err := json.Marshal(data)
	require.NoError(t, err)
	var got engine.InteractiveTurnIdentity
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, want, got, "SINK: the published wire payload names the exact accepted operation and held generation")
	assert.Equal(t, reason, data["reason"])
	assert.Equal(t, map[string]any{}, data["output"])
	return data
}

func TestConversationHandler_EndedEventCarriesAcceptedTurnIdentity(t *testing.T) {
	for _, sentinel := range []bool{false, true} {
		name := "user end"
		if sentinel {
			name = "model completion after recovery"
		}
		t.Run(name, func(t *testing.T) {
			r := newRRHarness(t, nil, sentinel)
			checkpoint := newCkFixture()
			intents := wiredHandler(t, r.h, checkpoint)
			checkpoint.committer.apply = func(ex *instance.NodeExecution) error {
				return r.execs.Update(context.Background(), ex)
			}
			prior, err := r.execs.GetByInstanceAndNode(context.Background(), r.id, "interact")
			require.NoError(t, err)
			previous := engine.InteractiveTurnIdentity{RunID: r.id, NodeID: "interact", InvocationID: uuid.New(), RequestID: uuid.New(), TurnIndex: 1, Generation: 1}
			prior.LLMConversation[engine.ConversationKeyTurnIdentity] = previous
			if sentinel {
				// Drive a real handler retry through the held lease. The successful
				// stream's receipt is the one consumed by the checkpoint commit.
				calls := 0
				r.h.(turnLeaseSetter).SetTurnLeases(r.leases, time.Minute)
				r.llm.streamCallFn = func(ctx context.Context, req engine.ChatRequest) (<-chan engine.ChatChunk, error) {
					calls++
					if calls == 1 {
						return interruptedThen(engine.MoveReasonExhausted, nil, "")(ctx, req)
					}
					return receiptStream("mac-b", false, "completed-session", engine.SentinelOpenTag(testNonce)+"{}"+engine.SentinelCloseTag(testNonce))(ctx, req)
				}
				require.NoError(t, r.h.HandleMessage(convoCtx(), r.id, "finish this session"))
			} else {
				_, err := r.h.EndSession(convoCtx(), r.id)
				require.NoError(t, err)
			}
			require.Len(t, intents.persisted, 1)
			require.Len(t, checkpoint.committer.commits, 1)
			commit := checkpoint.committer.commits[0]
			assert.Equal(t, intents.persisted[0].ID, commit.IntentID)
			reason := "user_ended"
			if sentinel {
				reason = "llm_completed"
				assert.Equal(t, int64(2), commit.SessionGeneration)
			}
			data := assertEndedTurnIdentity(t, r.bus, r.id, intents.persisted[0], commit.SessionGeneration, reason)
			assert.NotEqual(t, previous.RequestID.String(), data["requestId"], "ending is not attributed to the preceding committed turn")
			inst, err := r.inst.Get(context.Background(), r.id)
			require.NoError(t, err)
			assert.Equal(t, instance.StateQueued, inst.State)
		})
	}
}

func TestConversationHandler_EndedIdentityIsNotPublishedBeforeCommit(t *testing.T) {
	r := newRRHarness(t, nil, false)
	checkpoint := newCkFixture()
	intents := wiredHandler(t, r.h, checkpoint)
	checkpoint.committer.err = errors.New("turn commit unavailable")
	_, err := r.h.EndSession(convoCtx(), r.id)
	require.ErrorIs(t, err, checkpoint.committer.err)
	require.Len(t, intents.persisted, 1, "the operation was accepted, not refused before dispatch")
	assert.Empty(t, r.bus.eventsOfType(r.id, engine.EventTypeInteractiveEnded))
	assert.Empty(t, checkpoint.committer.commits)
	inst, err := r.inst.Get(context.Background(), r.id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateWaiting, inst.State)
}

func TestConversationHandler_GroupEndedEventCarriesAcceptedTurnIdentity(t *testing.T) {
	for _, abandon := range []bool{false, true} {
		name := "end"
		if abandon {
			name = "abandon"
		}
		t.Run(name, func(t *testing.T) {
			g := newGroupConvoFixture(t, true, true)
			checkpoint := newCkFixture()
			intents := wiredHandler(t, g.handler, checkpoint)
			checkpoint.committer.apply = func(ex *instance.NodeExecution) error {
				return g.nodeExecs.Update(context.Background(), ex)
			}
			if abandon {
				require.NoError(t, g.handler.AbandonSession(convoCtx(), g.parentID))
			} else {
				_, err := g.handler.EndSession(convoCtx(), g.parentID)
				require.NoError(t, err)
			}
			require.Len(t, intents.persisted, 1)
			require.Len(t, checkpoint.committer.commits, 1)
			commit := checkpoint.committer.commits[0]
			assert.Equal(t, intents.persisted[0].ID, commit.IntentID)
			reason := "user_ended"
			if abandon {
				reason = "abandoned"
			}
			data := assertEndedTurnIdentity(t, g.bus, g.parentID, intents.persisted[0], commit.SessionGeneration, reason)
			assert.Equal(t, engine.ConversationKindGroupResolution, data["sessionKind"])
			assert.Equal(t, g.runID.String(), data["groupRunId"], "resolution provenance survives identity stamping")
			assert.False(t, engine.IsOpenGroupResolutionSession(g.exec(g.sessionRow).LLMConversation))
			assert.Len(t, g.completer.all(), 1)
		})
	}
}
