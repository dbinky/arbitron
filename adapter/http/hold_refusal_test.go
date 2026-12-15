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
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// TestInstanceHandler_Retry_MaintenanceHold pins the wire answer to a retry the
// engine refused for the hold: 503 with its own code, not a generic server
// error and not a conflict the client would retry forever.
func TestInstanceHandler_Retry_MaintenanceHold(t *testing.T) {
	h, _, _, _, svc := newInstanceHandler()
	id := uuid.New()
	svc.retryFn = func(gotID uuid.UUID, _ map[string]any) error {
		return fmt.Errorf("instance %s: retry refused: %w", gotID, engine.ErrMaintenanceHold)
	}

	req := httptest.NewRequest(http.MethodPost, "/instances/"+id.String()+"/retry", nil)
	req = withChiURLParam(req, "id", id.String())
	w := httptest.NewRecorder()
	h.Retry(w, req)

	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	var resp adapthttp.ErrorResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "MAINTENANCE_HOLD", resp.Code)
}

// sendInteractive dials the instance's real WebSocket stream and sends one
// interactive.send, returning the interactive.error frame the handler wrote.
func sendInteractive(t *testing.T, srv *httptest.Server, instanceID uuid.UUID) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	wsURL := "ws" + srv.URL[len("http"):] + "/instances/" + instanceID.String() + "/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	defer conn.Close(websocket.StatusNormalClosure, "")

	msg := `{"type":"interactive.send","content":"hello"}`
	require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte(msg)))

	_, raw, err := conn.Read(ctx)
	require.NoError(t, err)
	var frame map[string]any
	require.NoError(t, json.Unmarshal(raw, &frame))
	return frame
}

// holdRefusedConversation returns a conversation handler whose every send is
// refused by the engine's maintenance hold.
func holdRefusedConversation() *mockConversationHandler {
	return &mockConversationHandler{
		handleMessageFn: func(_ context.Context, id uuid.UUID, _ string) error {
			return fmt.Errorf("conversation: instance %s: %w", id, engine.ErrMaintenanceHold)
		},
	}
}

// TestStreamHandler_InteractiveSend_MaintenanceHold pins the frame a held send
// gets on a per-instance stream: the existing interactive.error, with the
// machine-readable MAINTENANCE_HOLD code and a client-safe message.
func TestStreamHandler_InteractiveSend_MaintenanceHold(t *testing.T) {
	instRepo := newMockInstanceRepo()
	inst := testInstance(instance.StateRunning)
	instRepo.instances[inst.ID] = inst

	srv := newStreamTestServerWithConvo(instRepo, eventbus.New(), holdRefusedConversation())
	defer srv.Close()

	frame := sendInteractive(t, srv, inst.ID)

	assert.Equal(t, engine.EventTypeInteractiveError, frame["type"])
	data, ok := frame["data"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "MAINTENANCE_HOLD", data["code"])
	message, _ := data["message"].(string)
	assert.NotEmpty(t, message, "the client needs a message to show")
	assert.NotContains(t, message, "engine:", "the message is client-safe, not the internal error")
	assert.NotContains(t, frame, "sourceInstanceId", "a per-instance frame keeps its shape")
}

// TestStreamHandler_InteractiveSend_NonHoldErrorKeepsFrameShape pins the other
// half of the refusal contract: a failure with no machine-readable reason keeps
// the existing interactive.error frame, without a code field, so clients that
// predate the hold are unaffected.
func TestStreamHandler_InteractiveSend_NonHoldErrorKeepsFrameShape(t *testing.T) {
	instRepo := newMockInstanceRepo()
	inst := testInstance(instance.StateRunning)
	instRepo.instances[inst.ID] = inst

	convo := &mockConversationHandler{
		handleMessageFn: func(_ context.Context, _ uuid.UUID, _ string) error {
			return fmt.Errorf("conversation: %w", instance.ErrNotInteractiveWait)
		},
	}
	srv := newStreamTestServerWithConvo(instRepo, eventbus.New(), convo)
	defer srv.Close()

	frame := sendInteractive(t, srv, inst.ID)

	assert.Equal(t, engine.EventTypeInteractiveError, frame["type"])
	data, ok := frame["data"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "No active interactive session", data["message"])
	_, hasCode := data["code"]
	assert.False(t, hasCode, "a failure with no actionable reason keeps the existing frame shape")
}

// TestStreamSubtree_InteractiveSend_MaintenanceHold pins the same refusal on a
// subtree stream, which must still name the target instance.
func TestStreamSubtree_InteractiveSend_MaintenanceHold(t *testing.T) {
	h := newSubtreeHarness(instance.StateWaiting)
	h.convo = holdRefusedConversation()
	h.start(t, true, time.Minute, nil)
	ctx := testCtx(t)
	conn := h.dial(t, ctx, h.root)

	require.NoError(t, conn.Write(ctx, websocket.MessageText,
		[]byte(`{"type":"interactive.send","content":"hi","instanceId":"`+h.a.String()+`"}`)))

	f := readFrame(t, ctx, conn)
	assert.Equal(t, engine.EventTypeInteractiveError, f["type"])
	assert.Equal(t, h.a.String(), f["sourceInstanceId"], "a subtree frame names the refused target")
	assert.Equal(t, "MAINTENANCE_HOLD", f["data"].(map[string]any)["code"])
}
