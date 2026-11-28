package http_test

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/arbitron/arbitron/domain/runner"
)

func readSessionEvent(t *testing.T, ctx context.Context, conn *websocket.Conn) (string, json.RawMessage) {
	t.Helper()
	_, msg, err := conn.Read(ctx)
	require.NoError(t, err)
	var env struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(msg, &env))
	return env.Type, env.Data
}

func strictSessionDecode(t *testing.T, raw json.RawMessage, dst any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(dst), "the published payload matches the DTO exactly: %s", raw)
}

func TestStreamHandler_SessionEventsMatchTheirDTOs(t *testing.T) {
	instRepo := newMockInstanceRepo()
	bus := eventbus.New()
	inst := testInstance(instance.StateWaiting)
	nodeID := "chat"
	inst.CurrentNodeID = &nodeID
	inst.WorkflowSnapshot = map[string]any{"name": "wf", "nodes": []any{map[string]any{"id": nodeID, "type": "interactive_agent", "config": map[string]any{}}}}
	instRepo.instances[inst.ID] = inst
	nodeExecRepo := newMockNodeExecRepo()
	nodeExecRepo.executions = []*instance.NodeExecution{{InstanceID: inst.ID, NodeID: nodeID,
		LLMConversation: map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hi"}}}}}
	srv := newStreamTestServerFull(instRepo, nodeExecRepo, bus, nil)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):]+"/instances/"+inst.ID.String()+"/ws", nil)
	require.NoError(t, err)
	defer conn.Close(websocket.StatusNormalClosure, "")
	typ, _ := readSessionEvent(t, ctx, conn)
	require.Equal(t, engine.EventTypeInteractiveHistory, typ, "history confirms the handler has subscribed before publishing")

	turn := engine.InteractiveTurnIdentity{RunID: inst.ID, NodeID: "chat", InvocationID: uuid.New(), RequestID: uuid.New(), TurnIndex: 2, Generation: 3}
	engine.PublishTurnRestarted(bus, turn)
	engine.PublishContextNotice(bus, turn, "tool details and reasoning may be lost")

	typ, raw := readSessionEvent(t, ctx, conn)
	assert.Equal(t, engine.EventTypeInteractiveTurnRestarted, typ)
	var tr adapthttp.TurnRestartedEventDTO
	strictSessionDecode(t, raw, &tr)
	assert.Equal(t, adapthttp.TurnRestartedEventDTO{InstanceID: inst.ID.String(), NodeID: "chat", InvocationID: turn.InvocationID.String(), RequestID: turn.RequestID.String(), TurnIndex: 2, Generation: 3}, tr)

	typ, raw = readSessionEvent(t, ctx, conn)
	assert.Equal(t, engine.EventTypeInteractiveContextNotice, typ)
	var cn adapthttp.ContextNoticeEventDTO
	strictSessionDecode(t, raw, &cn)
	assert.Equal(t, adapthttp.ContextNoticeEventDTO{InstanceID: inst.ID.String(), NodeID: "chat", InvocationID: turn.InvocationID.String(), RequestID: turn.RequestID.String(), TurnIndex: 2, Generation: 3, Notice: "tool details and reasoning may be lost", Lossy: true}, cn)
}

func TestStreamHandler_HistoryCarriesPersistedLossyNotices(t *testing.T) {
	instRepo := newMockInstanceRepo()
	nodeExecRepo := newMockNodeExecRepo()
	bus := eventbus.New()
	nodeID := "chat"
	inst := testInstance(instance.StateWaiting)
	inst.CurrentNodeID = &nodeID
	inst.WorkflowSnapshot = map[string]any{"name": "wf", "nodes": []any{map[string]any{"id": "chat", "type": "interactive_agent", "config": map[string]any{}}}}
	instRepo.instances[inst.ID] = inst
	inv, req := uuid.New(), uuid.New()
	nodeExecRepo.executions = []*instance.NodeExecution{{
		ID: uuid.New(), InstanceID: inst.ID, NodeID: nodeID, Attempt: 1, Status: instance.NodeStatusSucceeded, StartedAt: time.Now(),
		LLMConversation: map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hi"}}},
		SessionMoves: []instance.SessionMoveRecord{
			{ID: uuid.New(), RunID: inst.ID, InvocationID: inv, NodeID: nodeID, FromRunner: "mac-a", ToRunner: "mac-b", Reason: "exhausted", Generation: 2},
			{ID: uuid.New(), RunID: inst.ID, InvocationID: inv, RequestID: req, TurnIndex: 2, NodeID: nodeID, FromRunner: "mac-b", ToRunner: "builtin", Reason: "logged_out", Lossy: true, Notice: "tool details and reasoning may be lost", Generation: 3},
			{ID: uuid.New(), RunID: inst.ID, NodeID: nodeID, Lossy: true, Notice: "", Generation: 4},
			{ID: uuid.New(), RunID: inst.ID, NodeID: "another-node", Lossy: true, Notice: "another session's notice", Generation: 5},
		},
	}}
	srv := newStreamTestServerFull(instRepo, nodeExecRepo, bus, nil)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):]+"/instances/"+inst.ID.String()+"/ws", nil)
	require.NoError(t, err)
	defer conn.Close(websocket.StatusNormalClosure, "")

	typ, raw := readSessionEvent(t, ctx, conn)
	require.Equal(t, engine.EventTypeInteractiveHistory, typ)
	var data struct {
		Notices []adapthttp.ContextNoticeEventDTO `json:"notices"`
	}
	require.NoError(t, json.Unmarshal(raw, &data))
	assert.Equal(t, []adapthttp.ContextNoticeEventDTO{{InstanceID: inst.ID.String(), NodeID: nodeID, InvocationID: inv.String(), RequestID: req.String(), TurnIndex: 2, Generation: 3, Notice: "tool details and reasoning may be lost", Lossy: true}}, data.Notices, "a reconnecting client still sees the loss notice; lossless moves add none")
}

func TestRemoteSession_ReconnectHistoryCarriesCommittedGenerationAndNotices(t *testing.T) {
	instRepo := newMockInstanceRepo()
	nodeExecRepo := newMockNodeExecRepo()
	bus := eventbus.New()
	nodeID := "chat"
	inst := testInstance(instance.StateWaiting)
	inst.CurrentNodeID = &nodeID
	inst.WorkflowSnapshot = map[string]any{"name": "wf", "nodes": []any{map[string]any{"id": "chat", "type": "interactive_agent", "config": map[string]any{}}}}
	instRepo.instances[inst.ID] = inst
	turn := engine.InteractiveTurnIdentity{RunID: inst.ID, NodeID: nodeID, InvocationID: uuid.New(), RequestID: uuid.New(), TurnIndex: 3, Generation: 5}
	// JSON round trip matches the committed conversation read from SQLite.
	conv, err := json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hi"}}, engine.ConversationKeyTurnIdentity: turn})
	require.NoError(t, err)
	var committed map[string]any
	require.NoError(t, json.Unmarshal(conv, &committed))
	nodeExecRepo.executions = []*instance.NodeExecution{{
		ID: uuid.New(), InstanceID: inst.ID, NodeID: nodeID, Attempt: 1, Status: instance.NodeStatusSucceeded, StartedAt: time.Now(),
		LLMConversation: committed, SessionInvocationID: turn.InvocationID, SessionGeneration: 5,
		SessionMoves: []instance.SessionMoveRecord{{ID: uuid.New(), RunID: inst.ID, InvocationID: turn.InvocationID, RequestID: turn.RequestID, TurnIndex: 3, NodeID: nodeID, Reason: "exhausted", Lossy: true, Notice: "tool details and reasoning may be lost", Generation: 5}},
	}}
	srv := newStreamTestServerFull(instRepo, nodeExecRepo, bus, nil)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):]+"/instances/"+inst.ID.String()+"/ws", nil)
	require.NoError(t, err)
	defer ws.Close(websocket.StatusNormalClosure, "")
	typ, raw := readSessionEvent(t, ctx, ws)
	require.Equal(t, engine.EventTypeInteractiveHistory, typ)
	var data struct {
		InvocationID string                            `json:"invocationId"`
		RequestID    string                            `json:"requestId"`
		TurnIndex    int                               `json:"turnIndex"`
		Generation   int64                             `json:"generation"`
		Notices      []adapthttp.ContextNoticeEventDTO `json:"notices"`
	}
	require.NoError(t, json.Unmarshal(raw, &data))
	assert.Equal(t, turn.InvocationID.String(), data.InvocationID)
	assert.Equal(t, turn.RequestID.String(), data.RequestID)
	assert.Equal(t, 3, data.TurnIndex)
	assert.Equal(t, int64(5), data.Generation, "the client discards frames below the committed generation after reconnect")
	require.Len(t, data.Notices, 1)
	assert.Equal(t, int64(5), data.Notices[0].Generation)

	legacy := *nodeExecRepo.executions[0]
	legacy.LLMConversation = map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hi"}}}
	nodeExecRepo.executions = []*instance.NodeExecution{&legacy}
	ws2, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):]+"/instances/"+inst.ID.String()+"/ws", nil)
	require.NoError(t, err)
	defer ws2.Close(websocket.StatusNormalClosure, "")
	typ, raw = readSessionEvent(t, ctx, ws2)
	require.Equal(t, engine.EventTypeInteractiveHistory, typ, "a session with no committed identity still gets its history")
	var bare map[string]any
	require.NoError(t, json.Unmarshal(raw, &bare))
	_, has := bare["requestId"]
	assert.False(t, has, "no identity field is invented from arrival order")
}

func TestStreamHandler_RouterHistoryLoadsExactMoveIdentityFromSQLite(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, sqlite.RunMigrations(db))
	instRepo := sqlite.NewInstanceRepo(db)
	nodeExecRepo := sqlite.NewNodeExecutionRepo(db)
	inst := testInstance(instance.StateWaiting)
	inst.ModelPins = map[string]string{}
	inst.ModelPinsVersion = instance.ModelPinsVersionSnapshot
	nodeID := "chat"
	inst.CurrentNodeID = &nodeID
	inst.WorkflowSnapshot = map[string]any{"name": "wf", "nodes": []any{map[string]any{"id": nodeID, "type": "interactive_agent", "config": map[string]any{}}}}
	require.NoError(t, sqlite.NewUserRepo(db).Create(ctx, &instance.User{ID: inst.OwnerID, Username: "session-history", Role: identity.RoleUser}))
	require.NoError(t, instRepo.Create(ctx, inst))
	turn := engine.InteractiveTurnIdentity{RunID: inst.ID, NodeID: nodeID, InvocationID: uuid.New(), RequestID: uuid.New(), TurnIndex: 3, Generation: 5}
	exec := &instance.NodeExecution{
		ID: uuid.New(), InstanceID: inst.ID, NodeID: nodeID, Attempt: 1, Status: instance.NodeStatusSucceeded, StartedAt: time.Now().UTC(),
		LLMConversation: map[string]any{"messages": []any{map[string]any{"role": "assistant", "content": "committed answer"}}, engine.ConversationKeyTurnIdentity: turn},
	}
	require.NoError(t, nodeExecRepo.Create(ctx, exec))
	move := instance.SessionMoveRecord{ID: uuid.New(), RunID: inst.ID, InvocationID: turn.InvocationID, RequestID: uuid.New(), TurnIndex: 4, NodeID: nodeID,
		FromRunner: "mac-a", ToRunner: "mac-b", Reason: "exhausted", Lossy: true, Notice: "tool details and reasoning may be lost", Generation: 6}
	in := engine.TurnIntent{ID: uuid.New(), RequestID: move.RequestID, RunID: inst.ID, InvocationID: turn.InvocationID, NodeID: nodeID,
		LeaseKey: "run:" + inst.ID.String(), Kind: engine.TurnIntentMove, TurnIndex: move.TurnIndex, SessionGeneration: move.Generation}
	// Use the durable move/intent writers, then close the prepared row through
	// the same history writer used by the move commit transaction.
	_, err = sqlite.NewSessionMoveRepo(db).BeginMove(ctx, runner.SessionMoveBegin{Intent: &in, State: runner.SessionMoveState{
		Move: move, State: runner.MoveStatePreparing, IntentID: in.ID, OwnsIntent: true, ExecutionID: exec.ID, JobID: uuid.New(),
	}})
	require.NoError(t, err)
	require.NoError(t, nodeExecRepo.RecordSessionMove(ctx, exec.ID, move))
	require.NoError(t, sqlite.NewTurnIntentRepo(db).Complete(ctx, in.ID))
	newer := in
	newer.ID, newer.RequestID, newer.TurnIndex = uuid.New(), uuid.New(), in.TurnIndex+1
	require.NoError(t, sqlite.NewTurnIntentRepo(db).Persist(ctx, newer))

	wfRepo, _, _, snapRepo, svc, files, _, cfg, qm, qr := newRouterTestDeps()
	svc.getFn = instRepo.Get
	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{
		Service: svc, Workflows: wfRepo, Instances: instRepo, NodeExecs: nodeExecRepo, Snapshots: snapRepo,
		FileReader: files, EventBus: eventbus.New(), Config: cfg, QueueManager: qm, QueueRepo: qr,
	}))
	defer srv.Close()
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(readCtx, "ws"+srv.URL[len("http"):]+"/api/v1/instances/"+inst.ID.String()+"/ws", nil)
	require.NoError(t, err)
	defer ws.Close(websocket.StatusNormalClosure, "")
	typ, raw := readSessionEvent(t, readCtx, ws)
	require.Equal(t, engine.EventTypeInteractiveHistory, typ)
	var data struct {
		NodeID       string                            `json:"nodeId"`
		InvocationID string                            `json:"invocationId"`
		RequestID    string                            `json:"requestId"`
		TurnIndex    int                               `json:"turnIndex"`
		Generation   int64                             `json:"generation"`
		Messages     []map[string]string               `json:"messages"`
		Notices      []adapthttp.ContextNoticeEventDTO `json:"notices"`
	}
	strictSessionDecode(t, raw, &data)
	assert.Equal(t, nodeID, data.NodeID)
	assert.Equal(t, turn.InvocationID.String(), data.InvocationID)
	assert.Equal(t, turn.RequestID.String(), data.RequestID, "the committed conversation, not the later move, owns the history turn")
	assert.Equal(t, turn.TurnIndex, data.TurnIndex)
	assert.Equal(t, move.Generation, data.Generation, "a committed move advances the generation beyond the last committed turn")
	assert.Equal(t, []map[string]string{{"role": "assistant", "content": "committed answer"}}, data.Messages)
	assert.Equal(t, []adapthttp.ContextNoticeEventDTO{{InstanceID: inst.ID.String(), NodeID: nodeID,
		InvocationID: move.InvocationID.String(), RequestID: move.RequestID.String(), TurnIndex: move.TurnIndex, Generation: move.Generation, Notice: move.Notice, Lossy: true}}, data.Notices)
}
