package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/eventbus"
	"github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"nhooyr.io/websocket"
)

type dashboardFixtureBus struct {
	engine.EventBus
	t      *testing.T
	runID  uuid.UUID
	frames []engine.Event
}

func (b *dashboardFixtureBus) Publish(runID uuid.UUID, event engine.Event) {
	require.Equal(b.t, b.runID, runID)
	require.False(b.t, event.Timestamp.IsZero())
	b.frames = append(b.frames, event)
}

// The fixture provider validates its real dispatch inputs rather than manufacturing
// events. ConversationHandler remains the token/message/ended/error producer.
type dashboardFixtureProvider struct {
	t       *testing.T
	turn    engine.InteractiveTurnIdentity
	binding provider.ResolvedBinding
	fail    bool
	legacy  bool
}

func (p dashboardFixtureProvider) RestoreTurnBinding(_ context.Context, accepted engine.AcceptedTurnBinding) (provider.ResolvedBinding, error) {
	want, err := engine.CaptureAcceptedTurnBinding(p.binding)
	require.NoError(p.t, err)
	require.Equal(p.t, want, accepted)
	return p.binding, nil
}
func (p dashboardFixtureProvider) Resolve(_ context.Context, alias string) (provider.ResolvedBinding, error) {
	require.Equal(p.t, "reviewer", alias)
	return p.binding, nil
}
func (p dashboardFixtureProvider) StreamProviderFor(binding provider.ResolvedBinding) (engine.ChatProvider, error) {
	require.Equal(p.t, p.binding, binding)
	return p, nil
}
func (p dashboardFixtureProvider) Chat(context.Context, engine.ChatRequest) (*engine.ChatResponse, error) {
	panic("interactive fixture must stream")
}
func (p dashboardFixtureProvider) StreamChat(ctx context.Context, req engine.ChatRequest) (<-chan engine.ChatChunk, error) {
	turn, ok := engine.TurnIdentityFromContext(ctx)
	require.True(p.t, ok)
	if p.legacy {
		require.Equal(p.t, p.turn.RunID, turn.RunID)
		require.Zero(p.t, turn.Generation, "legacy local guard supplies no durable generation")
	} else {
		require.Equal(p.t, p.turn, turn)
	}
	require.Equal(p.t, "continue the review", req.Prompt)
	require.Equal(p.t, p.binding.Model, req.Model)
	if p.fail {
		return nil, errors.New("private provider detail")
	}
	stream := make(chan engine.ChatChunk, 2)
	stream <- engine.ChatChunk{Token: "server answer"}
	stream <- engine.ChatChunk{Done: true, SessionID: "fixture-session"}
	close(stream)
	return stream, nil
}

type dashboardFixtureQueue struct {
	t            *testing.T
	runID, owner uuid.UUID
}

func (q dashboardFixtureQueue) Enqueue(_ context.Context, runID, owner uuid.UUID) (bool, error) {
	require.Equal(q.t, q.runID, runID)
	require.Equal(q.t, q.owner, owner)
	return true, nil
}
func (dashboardFixtureQueue) NotifyCapacityFreed(context.Context) {}

// Regenerate only with UPDATE_INTERACTIVE_DASHBOARD_FIXTURE=1. This captures
// production emitters and serializers; no wire event is written by hand.
func TestInteractiveIdentityDashboardFixture(t *testing.T) {
	at := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	turn := engine.InteractiveTurnIdentity{
		RunID: uuid.MustParse("11111111-1111-4111-8111-111111111111"), NodeID: "chat",
		InvocationID: uuid.MustParse("22222222-2222-4222-8222-222222222222"),
		RequestID:    uuid.MustParse("33333333-3333-4333-8333-333333333333"), TurnIndex: 2, Generation: 1,
	}
	require.NoError(t, turn.Validate())
	bus := &dashboardFixtureBus{EventBus: eventbus.New(), t: t, runID: turn.RunID}
	engine.PublishTurnRestarted(bus, turn)
	engine.PublishContextNotice(bus, turn, "tool details and reasoning may be lost")
	ctx := context.Background()
	var histories []engine.Event
	var acceptedError error
	var errorHandler *StreamHandler
	for _, mode := range []string{"message", "end", "error", "legacy"} {
		db, err := sqlite.Open(":memory:")
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		require.NoError(t, sqlite.RunMigrations(db))
		instances, execs := sqlite.NewInstanceRepo(db), sqlite.NewNodeExecutionRepo(db)
		owner := uuid.MustParse("44444444-4444-4444-8444-444444444444")
		require.NoError(t, sqlite.NewUserRepo(db).Create(ctx, &instance.User{ID: owner, Username: "fixture", Role: identity.RoleUser}))
		node := turn.NodeID
		inst := &instance.Instance{ID: turn.RunID, OwnerID: owner, WorkflowName: "fixture", State: instance.StateWaiting, Priority: "normal", CurrentNodeID: &node,
			ModelPins: map[string]string{}, ModelPinsVersion: instance.ModelPinsVersionSnapshot, Variables: map[string]any{},
			WorkflowSnapshot: map[string]any{"nodes": []any{map[string]any{"id": node, "type": "interactive_llm", "config": map[string]any{"model_profile": "reviewer"}}}}, CreatedAt: at, UpdatedAt: at}
		require.NoError(t, instances.Create(ctx, inst))
		exec := &instance.NodeExecution{ID: uuid.MustParse("55555555-5555-4555-8555-555555555555"), InstanceID: turn.RunID, NodeID: node, Attempt: 1,
			Status: instance.NodeStatusSucceeded, StartedAt: at, LLMConversation: map[string]any{
				engine.ConversationKeyTurnIdentity: turn, engine.ConversationKeySessionID: "fixture-session",
				engine.ConversationKeyMessages: []map[string]any{{"role": "user", "content": "review"}, {"role": "assistant", "content": "initial answer"}},
			}}
		require.NoError(t, execs.Create(ctx, exec))
		binding := provider.ResolvedBinding{Kind: provider.ProfileKindChat, Provider: "claude-cli", Model: "fixture-model"}
		accepted, err := engine.CaptureAcceptedTurnBinding(binding)
		require.NoError(t, err)
		in := engine.TurnIntent{ID: uuid.MustParse("66666666-6666-4666-8666-666666666666"), RunID: turn.RunID, NodeID: node,
			InvocationID: turn.InvocationID, RequestID: turn.RequestID, TurnIndex: turn.TurnIndex, SessionGeneration: turn.Generation,
			Kind: engine.TurnIntentMessage, LeaseKey: engine.RunLeaseKey(turn.RunID), OperationID: "turn/2", Binding: accepted,
			Model: binding.Model, Message: "continue the review", CreatedAt: at}
		if mode == "end" {
			in.Kind = engine.TurnIntentEnd
		}
		intents := sqlite.NewTurnIntentRepo(db)
		require.NoError(t, intents.Persist(ctx, in))
		p := dashboardFixtureProvider{t: t, turn: turn, binding: binding, fail: mode == "error", legacy: mode == "legacy"}
		handler := engine.NewConversationHandler(instances, execs, p, p, bus, dashboardFixtureQueue{t: t, runID: turn.RunID, owner: owner})
		// main: every turn write is guarded by "the run still waits at the node".
		handler.(interface {
			SetWaitCompleter(instance.InteractiveWaitCompleter)
		}).SetWaitCompleter(sqlite.NewQueueRepo(db))
		if p.legacy {
			caller := identity.WithIdentity(ctx, identity.Identity{UserID: owner, Role: identity.RoleUser})
			require.NoError(t, handler.HandleMessage(caller, inst.ID, in.Message))
			continue
		}
		handler.(interface {
			SetTurnBindingRestorer(engine.TurnBindingRestorer)
		}).SetTurnBindingRestorer(p)
		handler.(interface{ SetTurnIntents(engine.TurnIntentStore) }).SetTurnIntents(intents)
		handler.(interface {
			SetTurnLeases(engine.TurnLeaseStore, time.Duration)
		}).SetTurnLeases(sqlite.NewTurnLeaseRepo(db, "fixture"), time.Minute)
		err = handler.(engine.SessionRecoverer).ResumePendingTurn(ctx, in, nil)
		if mode == "error" {
			require.Error(t, err)
			acceptedError = err
			errorHandler = NewStreamHandler(instances, execs, bus, handler, nil)
			continue
		}
		require.NoError(t, err)
		if mode != "message" {
			continue
		}
		// Persist a real move/intent pair so history exercises the same SQL
		// read projection as reconnect, including exact persisted notices.
		move := instance.SessionMoveRecord{ID: uuid.MustParse("77777777-7777-4777-8777-777777777777"), RunID: turn.RunID, NodeID: node,
			InvocationID: turn.InvocationID, RequestID: uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"), TurnIndex: turn.TurnIndex, FromRunner: "mac-a", ToRunner: "mac-b",
			Reason: "exhausted", Generation: turn.Generation, Lossy: true, Notice: "tool details and reasoning may be lost", At: at}
		moveIntent := in
		moveIntent.ID = uuid.MustParse("99999999-9999-4999-8999-999999999999")
		moveIntent.Kind, moveIntent.RequestID = engine.TurnIntentMove, move.RequestID
		_, err = sqlite.NewSessionMoveRepo(db).BeginMove(ctx, runner.SessionMoveBegin{Intent: &moveIntent, State: runner.SessionMoveState{
			Move: move, State: runner.MoveStatePreparing, IntentID: moveIntent.ID, OwnsIntent: true, ExecutionID: exec.ID, JobID: uuid.MustParse("88888888-8888-4888-8888-888888888888"),
		}})
		require.NoError(t, err)
		require.NoError(t, execs.RecordSessionMove(ctx, exec.ID, move))
		stream := NewStreamHandler(instances, execs, bus, handler, nil)
		history, ok := stream.interactiveHistoryEvent(ctx, inst)
		require.True(t, ok)
		histories = append(histories, history)
		stored, err := execs.GetByInstanceAndNode(ctx, turn.RunID, node)
		require.NoError(t, err)
		delete(stored.LLMConversation, engine.ConversationKeyTurnIdentity)
		require.NoError(t, execs.Update(ctx, stored))
		legacy, ok := stream.interactiveHistoryEvent(ctx, inst)
		require.True(t, ok)
		histories = append(histories, legacy)
	}
	frames := append(bus.frames, histories...)
	// Use the actual per-instance WebSocket writers, including the sanitized
	// error writer (which deliberately is not an EventBus publication).
	finished := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			finished <- err
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for _, event := range frames {
			event.Timestamp = at
			if err := writeWSEvent(r.Context(), conn, event); err != nil {
				finished <- err
				return
			}
		}
		errorHandler.writeInteractiveError(r.Context(), conn, &sync.Mutex{}, "An error occurred processing your request", "", nil, acceptedError)
		finished <- nil
	}))
	defer srv.Close()
	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(readCtx, "ws"+srv.URL[len("http"):], nil)
	require.NoError(t, err)
	defer ws.Close(websocket.StatusNormalClosure, "")
	wire := make([]map[string]any, 0, len(frames)+1)
	for range len(frames) + 1 {
		_, raw, err := ws.Read(readCtx)
		require.NoError(t, err)
		var frame map[string]any
		require.NoError(t, json.Unmarshal(raw, &frame))
		// The error writer owns its wall clock; normalize only the envelope's
		// timestamp, never any producer identity or payload field.
		frame["timestamp"] = at.Format(time.RFC3339)
		wire = append(wire, frame)
	}
	require.NoError(t, <-finished)
	require.Len(t, wire, 13, "restart, notice, successful/failed user messages, token, assistant, end, legacy live frames, modern/legacy history, error")
	data, err := json.MarshalIndent(wire, "", "  ")
	require.NoError(t, err)
	data = append(data, '\n')
	path := filepath.Join("..", "..", "dashboard", "src", "api", "fixtures", "interactive-identity.json")
	if os.Getenv("UPDATE_INTERACTIVE_DASHBOARD_FIXTURE") == "1" {
		require.NoError(t, os.WriteFile(path, data, 0644))
	}
	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	require.JSONEq(t, string(data), string(saved), "interactive wire contract changed; regenerate and review dashboard decoding")
}
