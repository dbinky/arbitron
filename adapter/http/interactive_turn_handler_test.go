package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTurnService honors every behaviour-deciding argument: empty content is
// refused like the real service, and results/history are keyed by both ids.
type fakeTurnService struct {
	mu        sync.Mutex
	acceptErr error
	turns     map[uuid.UUID]instance.InteractiveTurn
	history   map[uuid.UUID]engine.InteractiveHistory
	readErr   error
	sent      []string
	sentTo    []uuid.UUID
}

func newFakeTurnService() *fakeTurnService {
	return &fakeTurnService{turns: map[uuid.UUID]instance.InteractiveTurn{}, history: map[uuid.UUID]engine.InteractiveHistory{}}
}

func (f *fakeTurnService) AcceptMessage(_ context.Context, id uuid.UUID, content string) (instance.InteractiveTurn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, content)
	f.sentTo = append(f.sentTo, id)
	if f.acceptErr != nil {
		return instance.InteractiveTurn{}, f.acceptErr
	}
	if strings.TrimSpace(content) == "" {
		return instance.InteractiveTurn{}, engine.ErrEmptyMessage
	}
	t := instance.InteractiveTurn{ID: uuid.New(), InstanceID: id, NodeID: "work", Status: instance.TurnPending, CreatedAt: time.Now().UTC()}
	f.turns[t.ID] = t
	return t, nil
}

func (f *fakeTurnService) TurnResult(_ context.Context, id, turnID uuid.UUID) (instance.InteractiveTurn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return instance.InteractiveTurn{}, f.readErr
	}
	t, ok := f.turns[turnID]
	if !ok || t.InstanceID != id {
		return instance.InteractiveTurn{}, fmt.Errorf("turn %s: %w", turnID, instance.ErrTurnNotFound)
	}
	return t, nil
}

func (f *fakeTurnService) History(_ context.Context, id uuid.UUID) (engine.InteractiveHistory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return engine.InteractiveHistory{}, f.readErr
	}
	h, ok := f.history[id]
	if !ok {
		return engine.InteractiveHistory{}, fmt.Errorf("instance %s: %w", id, instance.ErrNotFound)
	}
	return h, nil
}

func (f *fakeTurnService) SendMessageSync(context.Context, uuid.UUID, string) (instance.InteractiveTurn, error) {
	return instance.InteractiveTurn{}, errors.New("SendMessageSync is not used by REST")
}

func (f *fakeTurnService) SetLifetimeContext(context.Context) {}

func newTurnTestRouter(turns engine.InteractiveTurnService) http.Handler {
	wfRepo, instRepo, nodeExecRepo, snapRepo, svc, fileReader, bus, cfg, qm, qr := newRouterTestDeps()
	return adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{
		Service: svc, Workflows: wfRepo, Instances: instRepo, NodeExecs: nodeExecRepo, Snapshots: snapRepo,
		FileReader: fileReader, EventBus: bus, Config: cfg, QueueManager: qm, QueueRepo: qr,
		InteractiveTurns: turns,
	})
}

func doTurnRequest(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func decodeErrorBody(t *testing.T, w *httptest.ResponseRecorder) adapthttp.ErrorResponse {
	t.Helper()
	var e adapthttp.ErrorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &e), w.Body.String())
	return e
}

func TestInteractiveTurnHandler_StrictBodyDoesNotAcceptTwice(t *testing.T) {
	for name, body := range map[string]string{
		"empty": "", "malformed": `{"content":`,
		"second value":  `{"content":"x"} {"content":"y"}`,
		"trailing junk": `{"content":"x"} garbage`,
		"unknown field": `{"content":"x","unknown":true}`,
		"wrong type":    `{"content":12}`,
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeTurnService()
			w := doTurnRequest(t, newTurnTestRouter(fake), http.MethodPost, "/api/v1/instances/"+uuid.NewString()+"/interact/messages", body)
			assert.Equal(t, 400, w.Code, w.Body.String())
			assert.Empty(t, fake.sent, "rejected bodies never call AcceptMessage")
			assert.Empty(t, fake.turns, "no receipt is created")
		})
	}
	t.Run("nil body", func(t *testing.T) {
		fake := newFakeTurnService()
		r := withChiURLParam(httptest.NewRequest(http.MethodPost, "/x", nil), "id", uuid.NewString())
		r.Body = nil
		w := httptest.NewRecorder()
		adapthttp.NewInteractiveTurnHandler(fake).Send(w, r)
		assert.Equal(t, 400, w.Code)
		assert.Empty(t, fake.sent)
	})
}

func TestInteractiveTurnHandler_ErrorLogsAreSecretSafe(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	const secret = "sk-test-SYNTHETIC-0001"
	fake := newFakeTurnService()
	fake.acceptErr = fmt.Errorf("credential=%s upstream https://user:SYNTHETIC-PW@example.invalid/x", secret)
	fake.readErr = fake.acceptErr
	id := uuid.NewString()
	r := newTurnTestRouter(fake)
	for _, req := range []struct{ method, path string }{
		{http.MethodPost, "/interact/messages"},
		{http.MethodGet, "/interact/history"},
		{http.MethodGet, "/interact/turns/" + uuid.NewString()},
	} {
		logs.Reset()
		w := doTurnRequest(t, r, req.method, "/api/v1/instances/"+id+req.path, `{"content":"x"}`)
		require.Equal(t, 500, w.Code)
		assert.JSONEq(t, `{"error":"internal server error","code":"INTERNAL_ERROR"}`, w.Body.String())
		assert.Contains(t, logs.String(), id)
		assert.Contains(t, logs.String(), "INTERNAL_ERROR")
		assert.NotContains(t, logs.String(), secret)
		assert.NotContains(t, logs.String(), "SYNTHETIC-PW")
		assert.NotContains(t, logs.String(), "example.invalid")
	}
}

func TestInteractiveTurnHandler_SendReturns202ReceiptAndLocation(t *testing.T) {
	fake := newFakeTurnService()
	id := uuid.New()
	w := doTurnRequest(t, newTurnTestRouter(fake), http.MethodPost, "/api/v1/instances/"+id.String()+"/interact/messages", `{"content":"hi there"}`)

	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var receipt map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &receipt))
	require.Len(t, receipt, 3)
	assert.Equal(t, true, receipt["accepted"])
	assert.Equal(t, id.String(), receipt["instanceId"])
	turnID := receipt["turnId"].(string)
	assert.Equal(t, "/api/v1/instances/"+id.String()+"/interact/turns/"+turnID, w.Header().Get("Location"))
	assert.Equal(t, []string{"hi there"}, fake.sent)
	assert.Equal(t, []uuid.UUID{id}, fake.sentTo)
}

func TestInteractiveTurnHandler_TurnReturnsStoredResult(t *testing.T) {
	fake := newFakeTurnService()
	id := uuid.New()
	reply := "done"
	at := time.Date(2026, 12, 4, 9, 0, 1, 0, time.UTC)
	turn := instance.InteractiveTurn{ID: uuid.New(), InstanceID: id, NodeID: "work", Status: instance.TurnCompleted,
		Reply: &reply, CreatedAt: at.Add(-time.Second), CompletedAt: &at}
	fake.turns[turn.ID] = turn
	failed := instance.InteractiveTurn{ID: uuid.New(), InstanceID: id, NodeID: "work", Status: instance.TurnFailed,
		ErrorCode: "UPSTREAM_ERROR", ErrorMessage: "An error occurred processing your request", CreatedAt: at, CompletedAt: &at}
	fake.turns[failed.ID] = failed
	r := newTurnTestRouter(fake)

	w := doTurnRequest(t, r, http.MethodGet, "/api/v1/instances/"+id.String()+"/interact/turns/"+turn.ID.String(), "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, fmt.Sprintf(`{"turnId":%q,"instanceId":%q,"nodeId":"work","status":"completed","reply":"done",
		"sessionCompleted":false,"createdAt":"2026-12-04T09:00:00Z","completedAt":"2026-12-04T09:00:01Z"}`, turn.ID, id), w.Body.String())

	w = doTurnRequest(t, r, http.MethodGet, "/api/v1/instances/"+id.String()+"/interact/turns/"+failed.ID.String(), "")
	require.Equal(t, http.StatusOK, w.Code, "a failed turn is a successfully read result")
	assert.Contains(t, w.Body.String(), `"error":{"code":"UPSTREAM_ERROR","message":"An error occurred processing your request","status":502}`)

	w = doTurnRequest(t, r, http.MethodGet, "/api/v1/instances/"+uuid.New().String()+"/interact/turns/"+turn.ID.String(), "")
	assert.Equal(t, http.StatusNotFound, w.Code, "a turn id is scoped to its instance")
	assert.Equal(t, adapthttp.ErrorResponse{Error: "turn not found", Code: "NOT_FOUND"}, decodeErrorBody(t, w))
}

func TestInteractiveTurnHandler_HistoryReturnsConversation(t *testing.T) {
	fake := newFakeTurnService()
	id := uuid.New()
	fake.history[id] = engine.InteractiveHistory{InstanceID: id, NodeID: "work",
		Conversation: map[string]any{"messages": []any{map[string]any{"role": "assistant", "content": "hello"}}}}
	w := doTurnRequest(t, newTurnTestRouter(fake), http.MethodGet, "/api/v1/instances/"+id.String()+"/interact/history", "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, fmt.Sprintf(`{"instanceId":%q,"nodeId":"work","conversation":{"messages":[{"role":"assistant","content":"hello"}]}}`, id), w.Body.String())
}

func TestInteractiveTurnHandler_SendErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		body   adapthttp.ErrorResponse
	}{
		{"not found", instance.ErrNotFound, 404, adapthttp.ErrorResponse{Error: "instance not found", Code: "NOT_FOUND"}},
		{"forbidden", instance.ErrForbidden, 403, adapthttp.ErrorResponse{Error: "not allowed to send to this session", Code: "FORBIDDEN"}},
		{"not waiting", instance.ErrNotInteractiveWait, 409, adapthttp.ErrorResponse{Error: "no active interactive session", Code: "NOT_INTERACTIVE_WAIT"}},
		{"overlap", instance.ErrInteractiveTurnInProgress, 409, adapthttp.ErrorResponse{Error: "a turn is already in progress; wait for the current response", Code: "CONFLICT"}},
		{"not started", engine.ErrTurnServiceNotStarted, 503, adapthttp.ErrorResponse{Error: "interactive turns are not available until the server has started", Code: "UNAVAILABLE"}},
		{"unexpected", errors.New("database is locked"), 500, adapthttp.ErrorResponse{Error: "internal server error", Code: "INTERNAL_ERROR"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeTurnService()
			fake.acceptErr = fmt.Errorf("conversation: %w", tc.err)
			w := doTurnRequest(t, newTurnTestRouter(fake), http.MethodPost, "/api/v1/instances/"+uuid.NewString()+"/interact/messages", `{"content":"x"}`)
			assert.Equal(t, tc.status, w.Code)
			assert.Equal(t, tc.body, decodeErrorBody(t, w))
		})
	}
}

func TestInteractiveTurnHandler_BadInputs(t *testing.T) {
	fake := newFakeTurnService()
	r := newTurnTestRouter(fake)
	id := uuid.NewString()

	w := doTurnRequest(t, r, http.MethodPost, "/api/v1/instances/not-a-uuid/interact/messages", `{"content":"x"}`)
	assert.Equal(t, 400, w.Code)
	assert.Equal(t, adapthttp.ErrorResponse{Error: "invalid instance ID", Code: "BAD_REQUEST"}, decodeErrorBody(t, w))

	w = doTurnRequest(t, r, http.MethodPost, "/api/v1/instances/"+id+"/interact/messages", `{"content":`)
	assert.Equal(t, 400, w.Code)
	assert.Equal(t, adapthttp.ErrorResponse{Error: "invalid request body", Code: "BAD_REQUEST"}, decodeErrorBody(t, w))

	w = doTurnRequest(t, r, http.MethodPost, "/api/v1/instances/"+id+"/interact/messages", `{"content":"`+strings.Repeat("a", 1<<20)+`"}`)
	assert.Equal(t, 400, w.Code, "bodies over 1 MiB are refused")

	w = doTurnRequest(t, r, http.MethodPost, "/api/v1/instances/"+id+"/interact/messages", `{}`)
	assert.Equal(t, 400, w.Code)
	assert.Equal(t, adapthttp.ErrorResponse{Error: "content must not be empty", Code: "BAD_REQUEST"}, decodeErrorBody(t, w))

	w = doTurnRequest(t, r, http.MethodPost, "/api/v1/instances/"+id+"/interact/messages", `{"content":"   "}`)
	assert.Equal(t, 400, w.Code)
	assert.Equal(t, []string{"", "   "}, fake.sent, "malformed/oversized bodies never reach the service; missing content is sent as empty")

	w = doTurnRequest(t, r, http.MethodGet, "/api/v1/instances/"+id+"/interact/turns/not-a-uuid", "")
	assert.Equal(t, 400, w.Code)
	assert.Equal(t, adapthttp.ErrorResponse{Error: "invalid turn ID", Code: "BAD_REQUEST"}, decodeErrorBody(t, w))

	w = doTurnRequest(t, r, http.MethodGet, "/api/v1/instances/not-a-uuid/interact/history", "")
	assert.Equal(t, 400, w.Code)
}

func TestInteractiveTurnHandler_ReadErrors(t *testing.T) {
	fake := newFakeTurnService()
	r := newTurnTestRouter(fake)
	id := uuid.NewString()

	w := doTurnRequest(t, r, http.MethodGet, "/api/v1/instances/"+id+"/interact/history", "")
	assert.Equal(t, 404, w.Code, "a run the caller cannot see is not found")
	assert.Equal(t, adapthttp.ErrorResponse{Error: "instance not found", Code: "NOT_FOUND"}, decodeErrorBody(t, w))

	fake.readErr = fmt.Errorf("history: %w", instance.ErrNotInteractiveWait)
	w = doTurnRequest(t, r, http.MethodGet, "/api/v1/instances/"+id+"/interact/history", "")
	assert.Equal(t, 409, w.Code)
	assert.Equal(t, "NOT_INTERACTIVE_WAIT", decodeErrorBody(t, w).Code)

	fake.readErr = engine.ErrTurnServiceNotStarted
	w = doTurnRequest(t, r, http.MethodGet, "/api/v1/instances/"+id+"/interact/turns/"+uuid.NewString(), "")
	assert.Equal(t, 503, w.Code)
	assert.Equal(t, "UNAVAILABLE", decodeErrorBody(t, w).Code)
}

func TestRouter_InteractiveTurnRoutesAbsentWithoutService(t *testing.T) {
	r := newTurnTestRouter(nil)
	id := uuid.NewString()
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/instances/" + id + "/interact/messages"},
		{http.MethodGet, "/api/v1/instances/" + id + "/interact/turns/" + uuid.NewString()},
		{http.MethodGet, "/api/v1/instances/" + id + "/interact/history"},
	} {
		w := doTurnRequest(t, r, c.method, c.path, `{"content":"x"}`)
		assert.Contains(t, []int{http.StatusNotFound, http.StatusMethodNotAllowed}, w.Code, c.path)
	}
}

func TestInteractiveHandler_LegacyRoutesKeepConflictBody(t *testing.T) {
	convo := &mockConversationHandler{
		endSessionFn: func(context.Context, uuid.UUID) (map[string]any, error) {
			return nil, fmt.Errorf("conversation: %w", instance.ErrNotInteractiveWait)
		},
		abandonSessionFn: func(context.Context, uuid.UUID) error {
			return fmt.Errorf("conversation: %w", instance.ErrNotInteractiveWait)
		},
	}
	h := adapthttp.NewInteractiveHandler(convo, newMockInstanceRepo(), newMockNodeExecRepo())
	id := uuid.NewString()
	for name, serve := range map[string]http.HandlerFunc{"end": h.EndSession, "abandon": h.AbandonSession} {
		req := withChiURLParam(httptest.NewRequest(http.MethodPost, "/x", nil), "id", id)
		w := httptest.NewRecorder()
		serve(w, req)
		assert.Equal(t, http.StatusConflict, w.Code, name)
		assert.Equal(t, adapthttp.ErrorResponse{Error: "no active interactive session", Code: "CONFLICT"}, decodeErrorBody(t, w), name)
	}
}

// G-10, owner decision 2026-12-09: ending while a turn is in flight is 409
// CONFLICT with abandon's body, not a sanitized 500.
func TestInteractiveHandler_EndDuringTurnIsConflictLikeAbandon(t *testing.T) {
	inFlight := fmt.Errorf("conversation: %w", instance.ErrInteractiveTurnInProgress)
	convo := &mockConversationHandler{
		endSessionFn:     func(context.Context, uuid.UUID) (map[string]any, error) { return nil, inFlight },
		abandonSessionFn: func(context.Context, uuid.UUID) error { return inFlight },
	}
	h := adapthttp.NewInteractiveHandler(convo, newMockInstanceRepo(), newMockNodeExecRepo())
	id := uuid.NewString()
	for name, serve := range map[string]http.HandlerFunc{"end": h.EndSession, "abandon": h.AbandonSession} {
		req := withChiURLParam(httptest.NewRequest(http.MethodPost, "/x", nil), "id", id)
		w := httptest.NewRecorder()
		serve(w, req)
		assert.Equal(t, http.StatusConflict, w.Code, name)
		assert.Equal(t, adapthttp.ErrorResponse{Error: "a turn is in progress; wait for the current response", Code: "CONFLICT"}, decodeErrorBody(t, w), name)
	}
}
