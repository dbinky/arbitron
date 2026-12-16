package mcp_test

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/engine"
)

func TestInteractiveAbandonSession(t *testing.T) {
	t.Run("happy path returns the REST abandon result for the given instance", func(t *testing.T) {
		conv := &mockConversationHandler{}
		srv := newInteractiveServer(conv, nil)
		id := uuid.New()
		result := callTool(t, srv, "interactive_abandon_session", map[string]any{"instanceId": id.String()})
		require.False(t, result.IsError, extractText(t, result))
		assert.JSONEq(t, fmt.Sprintf(`{"status":"abandoned","instanceId":%q}`, id), extractText(t, result))
		assert.Equal(t, []uuid.UUID{id}, conv.abandonCalls)
	})

	t.Run("ordinary interactive session is CONFLICT and points at end_session", func(t *testing.T) {
		conv := &mockConversationHandler{abandonErr: fmt.Errorf("conversation: %w", engine.ErrNotResolutionSession)}
		srv := newInteractiveServer(conv, nil)
		msg := requireToolErrorCode(t, callTool(t, srv, "interactive_abandon_session", map[string]any{"instanceId": uuid.New().String()}), "CONFLICT")
		assert.Contains(t, msg, "interactive_end_session")
	})

	t.Run("missing or invalid instanceId is BAD_REQUEST and never reaches the handler", func(t *testing.T) {
		conv := &mockConversationHandler{}
		srv := newInteractiveServer(conv, nil)
		requireToolErrorCode(t, callTool(t, srv, "interactive_abandon_session", map[string]any{}), "BAD_REQUEST")
		requireToolErrorCode(t, callTool(t, srv, "interactive_abandon_session", map[string]any{"instanceId": "not-a-uuid"}), "BAD_REQUEST")
		assert.Empty(t, conv.abandonCalls)
	})

	t.Run("nil ConversationHandler is UNAVAILABLE", func(t *testing.T) {
		srv := newInteractiveServer(nil, &fakeTurnService{})
		requireToolErrorCode(t, callTool(t, srv, "interactive_abandon_session", map[string]any{"instanceId": uuid.New().String()}), "UNAVAILABLE")
	})
}
