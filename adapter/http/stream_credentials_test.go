package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/eventbus"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nhooyr.io/websocket"
)

func TestInteractiveSocket_ErrorsNeverLogCredentials(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(old)
	repo := newMockInstanceRepo()
	inst := testInstance(instance.StateRunning)
	repo.instances[inst.ID] = inst
	convo := &mockConversationHandler{handleMessageFn: func(context.Context, uuid.UUID, string) error {
		return errors.New("sk-test-SYNTHETIC-0001 https://user:SYNTHETIC-PW@example.invalid/x?api_key=SYNTHETIC-QUERY-SECRET distinctive-provider-response-body")
	}}
	srv := newStreamTestServerWithConvo(repo, eventbus.New(), convo)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):]+"/instances/"+inst.ID.String()+"/ws", nil)
	require.NoError(t, err)
	defer conn.Close(websocket.StatusNormalClosure, "")
	require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte(`{"type":"interactive.send","content":"hi"}`)))
	_, payload, err := conn.Read(ctx)
	require.NoError(t, err)
	var frame map[string]any
	require.NoError(t, json.Unmarshal(payload, &frame))
	assert.Equal(t, engine.EventTypeInteractiveError, frame["type"])
	assert.Equal(t, "An error occurred processing your request", frame["data"].(map[string]any)["message"])
	for _, secret := range []string{"sk-test-SYNTHETIC-0001", "user:SYNTHETIC-PW", "SYNTHETIC-QUERY-SECRET", "distinctive-provider-response-body"} {
		assert.NotContains(t, logs.String(), secret, "actual slog sink")
		assert.NotContains(t, string(payload), secret, "actual socket sink")
	}
	assert.Contains(t, logs.String(), inst.ID.String())
	assert.Contains(t, logs.String(), "INTERNAL_ERROR")
}
