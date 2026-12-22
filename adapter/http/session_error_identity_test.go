package http_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nhooyr.io/websocket"

	"github.com/arbitron/arbitron/adapter/eventbus"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
)

type failedSessionCall struct {
	binding provider.ResolvedBinding
	request engine.ChatRequest
	turn    engine.InteractiveTurnIdentity
	intent  *engine.TurnIntent
	err     error
}

type failingSessionStream struct {
	intents engine.TurnIntentStore
	calls   chan failedSessionCall
	binding provider.ResolvedBinding
}

func (s failingSessionStream) StreamProviderFor(b provider.ResolvedBinding) (engine.ChatProvider, error) {
	s.binding = b
	return s, nil
}
func (s failingSessionStream) Chat(context.Context, engine.ChatRequest) (*engine.ChatResponse, error) {
	panic("interactive turns must stream")
}
func (s failingSessionStream) StreamChat(ctx context.Context, req engine.ChatRequest) (<-chan engine.ChatChunk, error) {
	turn, _ := engine.TurnIdentityFromContext(ctx)
	in, err := s.intents.PendingFor(ctx, engine.RunLeaseKey(turn.RunID))
	s.calls <- failedSessionCall{binding: s.binding, request: req, turn: turn, intent: in, err: err}
	// A recoverable failure leaves the accepted intent available for retry.
	return nil, fmt.Errorf("private native credential detail: %w", engine.ErrNoSessionTarget)
}

func TestStreamHandler_RouterErrorCarriesExactAcceptedIdentity(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, sqlite.RunMigrations(db))
	instRepo := sqlite.NewInstanceRepo(db)
	execs := sqlite.NewNodeExecutionRepo(db)
	inst, exec := interactiveWaitInstance()
	inst.ModelPins, inst.ModelPinsVersion = map[string]string{}, instance.ModelPinsVersionSnapshot
	inst.WorkflowSnapshot = map[string]any{"nodes": []any{map[string]any{"id": exec.NodeID, "type": "interactive_llm", "config": map[string]any{"model_profile": "reviewer"}}}}
	require.NoError(t, sqlite.NewUserRepo(db).Create(ctx, &instance.User{ID: inst.OwnerID, Username: "error-identity", Role: identity.RoleUser}))
	require.NoError(t, instRepo.Create(ctx, inst))
	previous := engine.InteractiveTurnIdentity{RunID: inst.ID, NodeID: exec.NodeID, InvocationID: uuid.New(), RequestID: uuid.New(), TurnIndex: 1, Generation: 1}
	exec.LLMConversation[engine.ConversationKeyTurnIdentity] = previous
	require.NoError(t, execs.Create(ctx, exec))
	intents := sqlite.NewTurnIntentRepo(db)
	leases := sqlite.NewTurnLeaseRepo(db, "error-identity")
	invocations := sqlite.NewInvocationRepo(db)
	bus := eventbus.New()
	wfRepo, _, _, snapshots, service, files, _, cfg, queue, queueRepo := newRouterTestDeps()
	calls := make(chan failedSessionCall, 1)
	binding := provider.ResolvedBinding{Kind: provider.ProfileKindChat, Provider: "claude-cli", Model: "session-model"}
	convo := engine.NewConversationHandler(instRepo, execs, failingSessionStream{intents: intents, calls: calls}, probeProfileResolver{
		"reviewer": binding,
	}, bus, probeQueueManager{})
	// main: every turn write is guarded by "the run still waits at the node".
	convo.(interface {
		SetWaitCompleter(instance.InteractiveWaitCompleter)
	}).SetWaitCompleter(sqlite.NewQueueRepo(db))
	convo.(interface{ SetInvocationStore(engine.InvocationStore) }).SetInvocationStore(invocations)
	convo.(interface{ SetTurnIntents(engine.TurnIntentStore) }).SetTurnIntents(intents)
	convo.(interface {
		SetTurnLeases(engine.TurnLeaseStore, time.Duration)
	}).SetTurnLeases(leases, time.Minute)
	service.getFn = instRepo.Get
	router := adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{
		Service: service, Workflows: wfRepo, Instances: instRepo, NodeExecs: execs, Snapshots: snapshots,
		FileReader: files, EventBus: bus, Config: cfg, QueueManager: queue, QueueRepo: queueRepo, ConversationHandler: convo,
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		router.ServeHTTP(w, r.WithContext(identity.WithIdentity(r.Context(), identity.Identity{UserID: inst.OwnerID, Role: identity.RoleUser})))
	}))
	defer srv.Close()
	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(readCtx, "ws"+srv.URL[len("http"):]+"/api/v1/instances/"+inst.ID.String()+"/ws", nil)
	require.NoError(t, err)
	defer ws.Close(websocket.StatusNormalClosure, "")
	typ, _ := readSessionEvent(t, readCtx, ws)
	require.Equal(t, engine.EventTypeInteractiveHistory, typ)
	require.NoError(t, ws.Write(readCtx, websocket.MessageText, []byte(`{"type":"interactive.send","content":"please retry this exact message"}`)))
	// The send produces two frames on two independent paths: the user-message
	// echo is published on the bus and forwarded by the subscription, while the
	// error is written directly by the handler. Their order is not fixed, so
	// read until both arrived; otherwise a late echo would be taken for the
	// reply to the abandon below.
	var raw json.RawMessage
	var sawError, sawEcho bool
	for !sawError || !sawEcho {
		var frame json.RawMessage
		typ, frame = readSessionEvent(t, readCtx, ws)
		switch typ {
		case engine.EventTypeInteractiveError:
			require.False(t, sawError, "one send yields one error frame")
			sawError, raw = true, frame
		case engine.EventTypeInteractiveMessage:
			var echo struct{ Role, Content string }
			require.NoError(t, json.Unmarshal(frame, &echo))
			if echo.Role == "user" && echo.Content == "please retry this exact message" {
				sawEcho = true
			}
		}
	}
	in, err := intents.PendingFor(ctx, engine.RunLeaseKey(inst.ID))
	require.NoError(t, err)
	require.NotNil(t, in, "the real handler accepted and persisted a recoverable failed request")
	require.Equal(t, "please retry this exact message", in.Message)
	want := engine.TurnIdentityFromIntent(*in)
	require.NoError(t, want.Validate())
	assert.NotEqual(t, previous.RequestID, want.RequestID)
	select {
	case call := <-calls:
		require.NoError(t, call.err)
		require.NotNil(t, call.intent)
		assert.Equal(t, *in, *call.intent, "the provider was fed the exact durable accepted operation")
		assert.Equal(t, want, call.turn)
		assert.Equal(t, binding, call.binding)
		assert.Equal(t, in.Message, call.request.Prompt)
		assert.Equal(t, in.Model, call.request.Model)
	case <-readCtx.Done():
		t.Fatal("the real handler never dispatched the accepted turn to the stream provider")
	}
	var data struct {
		engine.InteractiveTurnIdentity
		Message string `json:"message"`
	}
	strictSessionDecode(t, raw, &data)
	assert.Equal(t, want, data.InteractiveTurnIdentity, "SINK: error identifies the failed accepted request, not the preceding committed turn")
	assert.Equal(t, "An error occurred processing your request", data.Message)
	assert.NotContains(t, string(raw), "credential")
	stored, err := execs.GetByInstanceAndNode(ctx, inst.ID, exec.NodeID)
	require.NoError(t, err)
	committed, ok := engine.CommittedTurnIdentity(stored.LLMConversation)
	require.True(t, ok)
	assert.Equal(t, previous, committed, "the failed turn did not overwrite committed history")
	state, err := instRepo.Get(ctx, inst.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateWaiting, state.State)
	lease, err := leases.Acquire(ctx, engine.RunLeaseKey(inst.ID), time.Minute)
	require.NoError(t, err, "the failed operation released its turn lease")
	require.NoError(t, leases.Release(ctx, lease))

	// Rejection before acceptance must not reuse the previous failed request's identity.
	require.NoError(t, ws.Write(readCtx, websocket.MessageText, []byte(`{"type":"interactive.abandon"}`)))
	typ, raw = readSessionEvent(t, readCtx, ws)
	require.Equal(t, engine.EventTypeInteractiveError, typ)
	var rejected map[string]any
	require.NoError(t, json.Unmarshal(raw, &rejected))
	assert.Equal(t, map[string]any{"message": "Only a gather conflict-resolution session can be abandoned."}, rejected)
}
