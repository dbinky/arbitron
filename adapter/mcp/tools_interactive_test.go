package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// --- Interactive fakes ---

// mockConversationHandler drives interactive_end_session and
// interactive_abandon_session; it records the instance it was asked about.
type mockConversationHandler struct {
	endOutput    map[string]any
	endErr       error
	endCalls     []uuid.UUID
	abandonErr   error
	abandonCalls []uuid.UUID
}

func (m *mockConversationHandler) HandleMessage(context.Context, uuid.UUID, string) error {
	return errors.New("mockConversationHandler: HandleMessage is not used by the MCP tools")
}

func (m *mockConversationHandler) EndSession(_ context.Context, id uuid.UUID) (map[string]any, error) {
	m.endCalls = append(m.endCalls, id)
	return m.endOutput, m.endErr
}

func (m *mockConversationHandler) AbandonSession(_ context.Context, id uuid.UUID) error {
	m.abandonCalls = append(m.abandonCalls, id)
	return m.abandonErr
}

type fakeSend struct {
	InstanceID uuid.UUID
	Content    string
}

// fakeTurnService honors its load-bearing arguments: by default a send
// returns a completed turn for the instance it was given whose reply echoes
// the content, and history echoes the instance id.
type fakeTurnService struct {
	mu        sync.Mutex
	sends     []fakeSend
	histories []uuid.UUID
	sendFn    func(id uuid.UUID, content string, n int) (instance.InteractiveTurn, error)
	historyFn func(id uuid.UUID) (engine.InteractiveHistory, error)
}

var fakeTurnClock = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func completedTurn(id uuid.UUID, content string, n int) instance.InteractiveTurn {
	reply := fmt.Sprintf("reply %d: %s", n, content)
	done := fakeTurnClock.Add(time.Duration(n) * time.Second)
	return instance.InteractiveTurn{
		ID:              uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("%s/%d", id, n))),
		InstanceID:      id,
		NodeID:          "talk",
		NodeExecutionID: uuid.NewSHA1(uuid.NameSpaceOID, []byte(id.String())),
		Status:          instance.TurnCompleted,
		Reply:           &reply,
		CreatedAt:       fakeTurnClock,
		CompletedAt:     &done,
	}
}

func (f *fakeTurnService) AcceptMessage(context.Context, uuid.UUID, string) (instance.InteractiveTurn, error) {
	return instance.InteractiveTurn{}, errors.New("fakeTurnService: AcceptMessage is not used by MCP")
}

func (f *fakeTurnService) TurnResult(context.Context, uuid.UUID, uuid.UUID) (instance.InteractiveTurn, error) {
	return instance.InteractiveTurn{}, errors.New("fakeTurnService: TurnResult is not used by MCP")
}

func (f *fakeTurnService) History(_ context.Context, id uuid.UUID) (engine.InteractiveHistory, error) {
	f.mu.Lock()
	f.histories = append(f.histories, id)
	fn := f.historyFn
	f.mu.Unlock()
	if fn != nil {
		return fn(id)
	}
	return engine.InteractiveHistory{
		InstanceID: id,
		NodeID:     "talk",
		Conversation: map[string]any{
			"sessionId": "s-1",
			"messages":  []any{map[string]any{"role": "assistant", "content": "Hi there!"}},
		},
	}, nil
}

func (f *fakeTurnService) SendMessageSync(_ context.Context, id uuid.UUID, content string) (instance.InteractiveTurn, error) {
	f.mu.Lock()
	f.sends = append(f.sends, fakeSend{InstanceID: id, Content: content})
	n := len(f.sends)
	fn := f.sendFn
	f.mu.Unlock()
	if fn != nil {
		return fn(id, content, n)
	}
	return completedTurn(id, content, n), nil
}

func (f *fakeTurnService) SetLifetimeContext(context.Context) {}

// --- Helpers ---

func newInteractiveServer(conv *mockConversationHandler, turns *fakeTurnService) *adaptmcp.Server {
	deps := &adaptmcp.Deps{}
	if conv != nil {
		deps.ConversationHandler = conv
	}
	if turns != nil {
		deps.InteractiveTurns = turns
	}
	srv := adaptmcp.NewServerWithDeps("test", "0.0.0", deps)
	adaptmcp.RegisterInteractiveTools(srv)
	return srv
}

func requireToolJSON(t *testing.T, want any, text string) {
	t.Helper()
	b, err := json.Marshal(want)
	require.NoError(t, err)
	require.JSONEq(t, string(b), text)
}

// --- interactive_send_message ---

func TestInteractiveSendMessage_ReturnsCapturedTurnForItsOwnArgs(t *testing.T) {
	turns := &fakeTurnService{}
	srv := newInteractiveServer(nil, turns)
	id := uuid.New()

	first := callTool(t, srv, "interactive_send_message", map[string]any{"instanceId": id.String(), "content": "one"})
	require.False(t, first.IsError, extractText(t, first))
	second := callTool(t, srv, "interactive_send_message", map[string]any{"instanceId": id.String(), "content": "two"})
	require.False(t, second.IsError, extractText(t, second))

	requireToolJSON(t, apimap.InteractiveTurnResult(completedTurn(id, "one", 1)), extractText(t, first))
	requireToolJSON(t, apimap.InteractiveTurnResult(completedTurn(id, "two", 2)), extractText(t, second))
	assert.Equal(t, []fakeSend{{id, "one"}, {id, "two"}}, turns.sends)
	assert.NotContains(t, extractText(t, first), `"accepted"`, "never the 202 acceptance receipt")
	assert.NotContains(t, extractText(t, first), `"sent"`, "the old acknowledgement is gone")
}

func TestInteractiveSendMessage_SessionCompletionReturnsOutput(t *testing.T) {
	turns := &fakeTurnService{sendFn: func(id uuid.UUID, content string, n int) (instance.InteractiveTurn, error) {
		turn := completedTurn(id, content, n)
		turn.SessionCompleted = true
		turn.Output = map[string]any{"summary": "done"}
		return turn, nil
	}}
	srv := newInteractiveServer(nil, turns)
	id := uuid.New()
	res := callTool(t, srv, "interactive_send_message", map[string]any{"instanceId": id.String(), "content": "finish"})
	require.False(t, res.IsError, extractText(t, res))
	want := completedTurn(id, "finish", 1)
	want.SessionCompleted = true
	want.Output = map[string]any{"summary": "done"}
	requireToolJSON(t, apimap.InteractiveTurnResult(want), extractText(t, res))
	var got apidto.InteractiveTurnResult
	require.NoError(t, json.Unmarshal([]byte(extractText(t, res)), &got))
	assert.True(t, got.SessionCompleted)
	assert.Equal(t, map[string]any{"summary": "done"}, got.Output)
}

func TestInteractiveSendMessage_FailedTurnIsCodedFromTheTurn(t *testing.T) {
	failed := func(id uuid.UUID, n int) instance.InteractiveTurn {
		turn := completedTurn(id, "boom", n)
		turn.Status = instance.TurnFailed
		turn.Reply = nil
		turn.ErrorCode = "UPSTREAM_ERROR"
		turn.ErrorMessage = "the model provider failed"
		return turn
	}
	for name, withErr := range map[string]bool{"failed status, nil error": false, "failed status with error": true} {
		t.Run(name, func(t *testing.T) {
			turns := &fakeTurnService{sendFn: func(id uuid.UUID, _ string, n int) (instance.InteractiveTurn, error) {
				if withErr {
					return failed(id, n), errors.New("openrouter: 500 body api_key=sk-test-SYNTHETIC-0001")
				}
				return failed(id, n), nil
			}}
			srv := newInteractiveServer(nil, turns)
			res := callTool(t, srv, "interactive_send_message", map[string]any{"instanceId": uuid.New().String(), "content": "boom"})
			msg := requireToolErrorCode(t, res, "UPSTREAM_ERROR")
			assert.Equal(t, "the model provider failed", msg, "the stored client-safe message, as the REST turn result reports it")
			assert.NotContains(t, extractText(t, res), "sk-test-SYNTHETIC-0001")
		})
	}
}

func TestInteractiveSendMessage_PreAcceptanceErrorsUseTheClassifier(t *testing.T) {
	cases := []struct {
		err      error
		code     string
		sanitize bool
	}{
		{fmt.Errorf("conversation: %w", instance.ErrNotFound), "NOT_FOUND", false},
		{fmt.Errorf("conversation: %w", instance.ErrForbidden), "FORBIDDEN", false},
		{fmt.Errorf("conversation: %w", instance.ErrNotInteractiveWait), "NOT_INTERACTIVE_WAIT", false},
		{fmt.Errorf("conversation: %w", instance.ErrInteractiveTurnInProgress), "CONFLICT", false},
		{engine.ErrEmptyMessage, "BAD_REQUEST", false},
		{engine.ErrTurnServiceNotStarted, "UNAVAILABLE", true},
		{errors.New("dial upstream https://user:SYNTHETIC-PW@example.invalid/x"), "INTERNAL_ERROR", true},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			turns := &fakeTurnService{sendFn: func(uuid.UUID, string, int) (instance.InteractiveTurn, error) {
				return instance.InteractiveTurn{}, tc.err
			}}
			srv := newInteractiveServer(nil, turns)
			res := callTool(t, srv, "interactive_send_message", map[string]any{"instanceId": uuid.New().String(), "content": "hi"})
			msg := requireToolErrorCode(t, res, tc.code)
			if tc.sanitize {
				assert.Equal(t, "internal server error", msg)
				assert.NotContains(t, extractText(t, res), "SYNTHETIC-PW")
			}
		})
	}
}

func TestInteractiveSendMessage_PendingResultIsInternal(t *testing.T) {
	turns := &fakeTurnService{sendFn: func(id uuid.UUID, content string, n int) (instance.InteractiveTurn, error) {
		turn := completedTurn(id, content, n)
		turn.Status = instance.TurnPending
		turn.Reply = nil
		turn.CompletedAt = nil
		return turn, nil
	}}
	srv := newInteractiveServer(nil, turns)
	res := callTool(t, srv, "interactive_send_message", map[string]any{"instanceId": uuid.New().String(), "content": "hi"})
	assert.Equal(t, "internal server error", requireToolErrorCode(t, res, "INTERNAL_ERROR"))
}

func TestInteractiveSendMessage_InvalidArgumentsNeverReachTheService(t *testing.T) {
	turns := &fakeTurnService{}
	srv := newInteractiveServer(nil, turns)
	for name, args := range map[string]map[string]any{
		"missing instanceId": {"content": "hi"},
		"invalid instanceId": {"instanceId": "not-a-uuid", "content": "hi"},
		"missing content":    {"instanceId": uuid.New().String()},
		"non-string content": {"instanceId": uuid.New().String(), "content": 7},
	} {
		t.Run(name, func(t *testing.T) {
			requireToolErrorCode(t, callTool(t, srv, "interactive_send_message", args), "BAD_REQUEST")
		})
	}
	assert.Empty(t, turns.sends)
}

func TestInteractiveSendMessage_EmptyContentIsDecidedByTheService(t *testing.T) {
	turns := &fakeTurnService{sendFn: func(_ uuid.UUID, content string, _ int) (instance.InteractiveTurn, error) {
		if content == "" {
			return instance.InteractiveTurn{}, engine.ErrEmptyMessage
		}
		return instance.InteractiveTurn{}, errors.New("unexpected content")
	}}
	srv := newInteractiveServer(nil, turns)
	id := uuid.New()
	requireToolErrorCode(t, callTool(t, srv, "interactive_send_message", map[string]any{"instanceId": id.String(), "content": ""}), "BAD_REQUEST")
	assert.Equal(t, []fakeSend{{id, ""}}, turns.sends, "same validation point as REST POST /interact/messages")
}

func TestInteractiveSendMessage_NilServiceIsUnavailable(t *testing.T) {
	srv := newInteractiveServer(&mockConversationHandler{}, nil)
	res := callTool(t, srv, "interactive_send_message", map[string]any{"instanceId": uuid.New().String(), "content": "hi"})
	assert.Equal(t, "interactive sessions not available", requireToolErrorCode(t, res, "UNAVAILABLE"))
}

// --- interactive_get_history ---

func TestInteractiveGetHistory_ReadsThroughTheService(t *testing.T) {
	turns := &fakeTurnService{}
	srv := newInteractiveServer(nil, turns)
	id := uuid.New()
	res := callTool(t, srv, "interactive_get_history", map[string]any{"instanceId": id.String()})
	require.False(t, res.IsError, extractText(t, res))
	want, err := turns.History(context.Background(), id)
	require.NoError(t, err)
	requireToolJSON(t, apimap.InteractiveHistory(want), extractText(t, res))
	assert.Equal(t, []uuid.UUID{id, id}, turns.histories, "the tool asked for exactly the requested instance")
}

func TestInteractiveGetHistory_Errors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{fmt.Errorf("history: %w", instance.ErrNotFound), "NOT_FOUND"},
		{fmt.Errorf("history: %w", instance.ErrNotInteractiveWait), "NOT_INTERACTIVE_WAIT"},
		{errors.New("sqlite: disk I/O error at /var/lib/x"), "INTERNAL_ERROR"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			turns := &fakeTurnService{historyFn: func(uuid.UUID) (engine.InteractiveHistory, error) {
				return engine.InteractiveHistory{}, tc.err
			}}
			srv := newInteractiveServer(nil, turns)
			res := callTool(t, srv, "interactive_get_history", map[string]any{"instanceId": uuid.New().String()})
			requireToolErrorCode(t, res, tc.code)
			assert.NotContains(t, extractText(t, res), "/var/lib/x")
		})
	}
	srv := newInteractiveServer(nil, &fakeTurnService{})
	requireToolErrorCode(t, callTool(t, srv, "interactive_get_history", map[string]any{"instanceId": "nope"}), "BAD_REQUEST")
	nilSrv := newInteractiveServer(&mockConversationHandler{}, nil)
	requireToolErrorCode(t, callTool(t, nilSrv, "interactive_get_history", map[string]any{"instanceId": uuid.New().String()}), "UNAVAILABLE")
}

// --- interactive_end_session ---

func TestInteractiveEndSession_ReturnsTheRESTEnvelope(t *testing.T) {
	conv := &mockConversationHandler{endOutput: map[string]any{"summary": "session ended", "score": float64(42)}}
	srv := newInteractiveServer(conv, nil)
	id := uuid.New()
	res := callTool(t, srv, "interactive_end_session", map[string]any{"instanceId": id.String()})
	require.False(t, res.IsError, extractText(t, res))
	assert.JSONEq(t, `{"output":{"summary":"session ended","score":42}}`, extractText(t, res))
	assert.Equal(t, []uuid.UUID{id}, conv.endCalls)

	empty := newInteractiveServer(&mockConversationHandler{}, nil)
	res = callTool(t, empty, "interactive_end_session", map[string]any{"instanceId": id.String()})
	require.False(t, res.IsError)
	assert.JSONEq(t, `{"output":{}}`, extractText(t, res), "nil output is an empty object, as REST writes it")
}

func TestInteractiveEndAndAbandon_ErrorsMirrorREST(t *testing.T) {
	end := []struct {
		err      error
		code     string
		sanitize bool
	}{
		{fmt.Errorf("conversation: %w", instance.ErrNotFound), "NOT_FOUND", false},
		{fmt.Errorf("conversation: %w", instance.ErrNotInteractiveWait), "CONFLICT", false},
		{fmt.Errorf("conversation: %w", instance.ErrInteractiveTurnInProgress), "CONFLICT", false}, // G-10, owner decision 2026-12-09
		{fmt.Errorf("conversation: %w", instance.ErrForbidden), "INTERNAL_ERROR", true},
		{errors.New("persist empty output: database is locked"), "INTERNAL_ERROR", true},
	}
	for _, tc := range end {
		t.Run("end/"+tc.err.Error(), func(t *testing.T) {
			srv := newInteractiveServer(&mockConversationHandler{endErr: tc.err}, nil)
			msg := requireToolErrorCode(t, callTool(t, srv, "interactive_end_session", map[string]any{"instanceId": uuid.New().String()}), tc.code)
			if tc.sanitize {
				assert.Equal(t, "internal server error", msg)
			}
		})
	}
	abandon := []struct {
		err  error
		code string
	}{
		{fmt.Errorf("conversation: %w", instance.ErrNotFound), "NOT_FOUND"},
		{fmt.Errorf("conversation: %w", instance.ErrForbidden), "FORBIDDEN"},
		{fmt.Errorf("conversation: %w", engine.ErrNotResolutionSession), "CONFLICT"},
		{fmt.Errorf("conversation: %w", instance.ErrNotInteractiveWait), "CONFLICT"},
		{fmt.Errorf("conversation: %w", instance.ErrInteractiveTurnInProgress), "CONFLICT"},
		{errors.New("completer: database is locked"), "INTERNAL_ERROR"},
	}
	for _, tc := range abandon {
		t.Run("abandon/"+tc.err.Error(), func(t *testing.T) {
			srv := newInteractiveServer(&mockConversationHandler{abandonErr: tc.err}, nil)
			requireToolErrorCode(t, callTool(t, srv, "interactive_abandon_session", map[string]any{"instanceId": uuid.New().String()}), tc.code)
		})
	}
}

func TestInteractiveEndSession_ArgumentsAndAvailability(t *testing.T) {
	conv := &mockConversationHandler{}
	srv := newInteractiveServer(conv, nil)
	requireToolErrorCode(t, callTool(t, srv, "interactive_end_session", map[string]any{}), "BAD_REQUEST")
	requireToolErrorCode(t, callTool(t, srv, "interactive_end_session", map[string]any{"instanceId": "nope"}), "BAD_REQUEST")
	assert.Empty(t, conv.endCalls)
	nilSrv := newInteractiveServer(nil, &fakeTurnService{})
	assert.Equal(t, "interactive sessions not available",
		requireToolErrorCode(t, callTool(t, nilSrv, "interactive_end_session", map[string]any{"instanceId": uuid.New().String()}), "UNAVAILABLE"))
}
