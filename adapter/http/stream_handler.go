package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"nhooyr.io/websocket"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
)

// inboundMessage represents a JSON message received from the WebSocket client.
// InstanceID is required in subtree mode; per-instance mode ignores it.
type inboundMessage struct {
	Type       string `json:"type"`
	Content    string `json:"content,omitempty"`
	InstanceID string `json:"instanceId,omitempty"`
}

// interactiveErrorEvent is sent back to the client when an interactive
// operation fails. Accepted failures carry the exact turn identity;
// SourceInstanceID is set only on subtree streams. Code is set only when the
// failure has a machine-readable reason the client acts on (today:
// MAINTENANCE_HOLD); it is absent otherwise, keeping the existing frame shape.
type interactiveErrorEvent struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Data      struct {
		*engine.InteractiveTurnIdentity
		Message string `json:"message"`
		Code    string `json:"code,omitempty"`
	} `json:"data"`
	SourceInstanceID *uuid.UUID `json:"sourceInstanceId,omitempty"`
}

// wsMaxReadMessageSize is the maximum size (in bytes) of a single inbound
// WebSocket message. Messages exceeding this limit are rejected by the
// library, which prevents memory exhaustion from oversized payloads.
const wsMaxReadMessageSize = 64 * 1024 // 64 KiB

// streamInstanceGetter is the scoped read the per-instance stream uses to
// authorize a connection: GetInstance returns ErrNotFound for both a missing
// instance and one the caller may not view (no existence leak).
type streamInstanceGetter interface {
	GetInstance(ctx context.Context, id uuid.UUID) (*instance.Instance, error)
}

// StreamHandler handles WebSocket connections for streaming workflow events.
type StreamHandler struct {
	instances           instance.InstanceRepository
	nodeExecs           instance.NodeExecutionRepository
	eventBus            engine.EventBus
	conversationHandler engine.ConversationHandler
	service             streamInstanceGetter

	// Subtree mode is enabled by SetSubtreeStreaming; otherwise it returns 501.
	subtree        SubtreeSubscriber
	activity       GraphStateService
	subtreeRecheck time.Duration
}

// NewStreamHandler creates a new StreamHandler with its dependencies.
// nodeExecs and conversationHandler may be nil if interactive messaging is not needed.
// service provides the connect-time ownership check (Engine.GetInstance).
func NewStreamHandler(instances instance.InstanceRepository, nodeExecs instance.NodeExecutionRepository, eventBus engine.EventBus, conversationHandler engine.ConversationHandler, service streamInstanceGetter) *StreamHandler {
	return &StreamHandler{
		instances:           instances,
		nodeExecs:           nodeExecs,
		eventBus:            eventBus,
		conversationHandler: conversationHandler,
		service:             service,
	}
}

// isTerminalState returns true if the given state is a final state.
func isTerminalState(state instance.State) bool {
	switch state {
	case instance.StateCompleted, instance.StateFailed, instance.StateCancelled:
		return true
	default:
		return false
	}
}

// isTerminalEvent returns true if the event represents a transition to a terminal state.
// Recognises both the engine's domain events (instance.completed, instance.failed,
// instance.cancelled) and the generic state_changed event shape.
func isTerminalEvent(evt engine.Event) bool {
	switch evt.Type {
	case engine.EventTypeInstanceCompleted, engine.EventTypeInstanceFailed, engine.EventTypeInstanceCancelled:
		return true
	}

	if evt.Type != "state_changed" {
		return false
	}

	// Data may be a string state or a map with a "state" key.
	switch d := evt.Data.(type) {
	case string:
		return isTerminalState(instance.State(d))
	case map[string]any:
		if s, ok := d["state"].(string); ok {
			return isTerminalState(instance.State(s))
		}
	}
	return false
}

// HandleWebSocket handles GET /instances/{id}/ws to stream events over WebSocket.
func (h *StreamHandler) HandleWebSocket(w http.ResponseWriter, r *http.Request) {
	// Parse instance ID.
	idStr := chi.URLParam(r, "id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID: "+idStr)
		return
	}

	// Authorize before upgrading: GetInstance enforces per-user visibility and
	// returns ErrNotFound for both a missing instance and one the caller may not
	// view (no existence leak). Rejection happens before websocket.Accept, so an
	// unauthorized client gets a plain HTTP 404 and never an upgraded socket or a
	// bus subscription.
	inst, err := h.service.GetInstance(r.Context(), id)
	if err != nil {
		if errors.Is(err, instance.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "instance not found")
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to get instance")
		return
	}

	// Subtree lifetime depends on all visible descendants, not only this run.
	if r.URL.Query().Get("subtree") == "1" {
		h.handleSubtree(w, r, inst)
		return
	}

	// Upgrade to WebSocket.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		// Accept writes its own HTTP error response on failure.
		return
	}
	defer conn.Close(websocket.StatusInternalError, "unexpected close")

	// Limit inbound message size to prevent memory exhaustion from oversized payloads.
	conn.SetReadLimit(wsMaxReadMessageSize)

	ctx := r.Context()

	// If instance is already in a terminal state, send one state_changed event and close.
	if isTerminalState(inst.State) {
		terminalEvt := engine.Event{
			Type:      "state_changed",
			Timestamp: time.Now().UTC(),
			Data:      map[string]any{"state": string(inst.State)},
		}
		writeWSEvent(ctx, conn, terminalEvt)
		conn.Close(websocket.StatusNormalClosure, "instance is terminal")
		return
	}

	// Subscribe to events for this instance.
	ch, unsub := h.eventBus.Subscribe(id)
	defer unsub()

	// History hydration: if the instance is in interactive wait, send
	// the full conversation history as the first WebSocket event.
	h.sendInteractiveHistory(ctx, conn, inst)

	// writeMu coordinates WebSocket writes between the outbound event loop
	// and the read goroutine (which may send interactive.error events).
	var writeMu sync.Mutex

	// Start a goroutine to read and route inbound messages.
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			h.handleInteractiveInbound(ctx, conn, &writeMu, id, data)
		}
	}()

	// Stream events to the client.
	for {
		select {
		case evt, ok := <-ch:
			if !ok {
				// Channel closed (e.g. bus shutdown).
				conn.Close(websocket.StatusNormalClosure, "event stream ended")
				return
			}
			writeMu.Lock()
			err := writeWSEvent(ctx, conn, evt)
			writeMu.Unlock()
			if err != nil {
				return
			}
			// If this was a terminal state change, close the connection.
			if isTerminalEvent(evt) {
				conn.Close(websocket.StatusNormalClosure, "instance reached terminal state")
				return
			}
		case <-clientDone:
			return
		case <-ctx.Done():
			conn.Close(websocket.StatusGoingAway, "server shutting down")
			return
		}
	}
}

// handleInteractiveInbound parses an inbound JSON message and routes it to the appropriate
// handler. Unknown message types are silently ignored for forward compatibility.
func (h *StreamHandler) handleInteractiveInbound(ctx context.Context, conn *websocket.Conn, writeMu *sync.Mutex, instanceID uuid.UUID, data []byte) {
	var msg inboundMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		slog.Warn("stream: ignoring malformed inbound message", "error", err)
		return
	}

	h.routeInteractive(ctx, conn, writeMu, instanceID, msg, nil)
}

// routeInteractive dispatches a control to the named session. A non-nil source
// stamps subtree error frames; accepted failures also carry the turn identity.
func (h *StreamHandler) routeInteractive(ctx context.Context, conn *websocket.Conn, writeMu *sync.Mutex, instanceID uuid.UUID, msg inboundMessage, source *uuid.UUID) {
	if h.conversationHandler == nil {
		// No conversation handler wired — ignore interactive messages.
		return
	}

	var handlerErr error
	switch msg.Type {
	case "interactive.send":
		handlerErr = h.conversationHandler.HandleMessage(ctx, instanceID, msg.Content)
	case "interactive.end":
		_, handlerErr = h.conversationHandler.EndSession(ctx, instanceID)
	case "interactive.abandon":
		handlerErr = h.conversationHandler.AbandonSession(ctx, instanceID)
	default:
		// Unknown type — silently ignore for forward compatibility.
		return
	}

	if handlerErr != nil {
		// Use the same client-safe mapping as stored turn failures. Log only
		// identifiers and stable codes, never credential-bearing error chains.
		// Only a maintenance hold carries a code to the client, so it can tell a
		// temporary hold from a real failure.
		code, clientMsg := engine.ClassifyTurnFailure(handlerErr)
		var clientCode string
		switch {
		case errors.Is(handlerErr, engine.ErrNotResolutionSession):
			clientMsg = "Only a gather conflict-resolution session can be abandoned."
		case code == engine.TurnCodeMaintenanceHold:
			// Work started by hand is refused while the server is held.
			clientCode = code
		case code == "CONFLICT":
			// Not a server fault — a benign double-send/retry. Log at Warn (never
			// slog.Error, so it doesn't page on-call) with instanceID + caller for
			// abuse/retry-storm visibility.
			caller := "unknown"
			if id, ok := identity.FromContext(ctx); ok {
				caller = id.UserID.String()
			}
			slog.Warn("interactive turn-in-progress rejected", "instanceID", instanceID, "type", msg.Type, "caller", caller)
		case code != "NOT_FOUND" && code != "NOT_INTERACTIVE_WAIT":
			slog.Error("interactive handler error", "instanceID", instanceID, "type", msg.Type, "code", code)
		}

		h.writeInteractiveError(ctx, conn, writeMu, clientMsg, clientCode, source, handlerErr)
	}
}

// writeInteractiveError sends a sanitized interactive.error frame under writeMu.
// code is empty for failures the client has no machine-readable reason for. The
// cause supplies only the accepted identity, never client-visible error text.
func (h *StreamHandler) writeInteractiveError(ctx context.Context, conn *websocket.Conn, writeMu *sync.Mutex, clientMsg, code string, source *uuid.UUID, cause error) {
	errEvt := interactiveErrorEvent{
		Type:             engine.EventTypeInteractiveError,
		Timestamp:        time.Now().UTC(),
		SourceInstanceID: source,
	}
	errEvt.Data.Message = clientMsg
	var turnErr *engine.InteractiveTurnError
	if errors.As(cause, &turnErr) {
		turn := turnErr.TurnIdentity()
		errEvt.Data.InteractiveTurnIdentity = &turn
	}
	errEvt.Data.Code = code
	errData, err := json.Marshal(errEvt)
	if err != nil {
		slog.Error("stream: failed to marshal interactive.error", "error", err)
		return
	}
	writeMu.Lock()
	writeCtx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
	writeErr := conn.Write(writeCtx, websocket.MessageText, errData)
	cancel()
	writeMu.Unlock()
	if writeErr != nil {
		slog.Error("stream: failed to write interactive.error", "error", writeErr)
	}
}

// sendInteractiveHistory checks if the instance is in interactive wait state
// and, if so, sends an interactive.history event with the full conversation.
func (h *StreamHandler) sendInteractiveHistory(ctx context.Context, conn *websocket.Conn, inst *instance.Instance) {
	historyEvt, ok := h.interactiveHistoryEvent(ctx, inst)
	if !ok {
		return
	}
	if err := writeWSEvent(ctx, conn, historyEvt); err != nil {
		slog.Warn("stream: failed to send interactive.history", "instanceId", inst.ID, "error", err)
	}
}

// interactiveHistoryEvent builds history for an interactive wait or an open
// group-resolution session, but not a group wait trace or an ended session.
func (h *StreamHandler) interactiveHistoryEvent(ctx context.Context, inst *instance.Instance) (engine.Event, bool) {
	if inst.State != instance.StateWaiting || inst.CurrentNodeID == nil || *inst.CurrentNodeID == "" || h.nodeExecs == nil {
		return engine.Event{}, false
	}

	nodeID := *inst.CurrentNodeID

	// A group wait is interactive only when its record is an open resolution.
	interactive := apimap.IsInteractiveNode(inst.WorkflowSnapshot, nodeID)
	if !interactive && !isGroupNode(inst.WorkflowSnapshot, nodeID) {
		return engine.Event{}, false
	}

	// Load the node execution record.
	nodeExec, err := h.nodeExecs.GetByInstanceAndNode(ctx, inst.ID, nodeID)
	if err != nil {
		slog.Warn("stream: failed to load node execution for history hydration", "instanceId", inst.ID, "nodeId", nodeID, "error", err)
		return engine.Event{}, false
	}

	if !interactive && !engine.IsOpenGroupResolutionSession(nodeExec.LLMConversation) {
		return engine.Event{}, false
	}

	// Extract messages from llm_conversation.
	var messages any
	if nodeExec.LLMConversation != nil {
		if msgs, ok := nodeExec.LLMConversation["messages"]; ok {
			messages = msgs
		}
	}
	if messages == nil {
		messages = []any{}
	}

	data := map[string]any{"nodeId": nodeID, "messages": messages}
	if notices := contextNotices(inst.ID, nodeID, nodeExec.SessionMoves); len(notices) > 0 {
		data["notices"] = notices
	}
	// Legacy sessions have no committed identity; never infer it from frames.
	if turn, ok := engine.CommittedTurnIdentity(nodeExec.LLMConversation); ok {
		data["invocationId"], data["requestId"] = turn.InvocationID.String(), turn.RequestID.String()
		generation := max(turn.Generation, nodeExec.SessionGeneration)
		data["turnIndex"], data["generation"] = turn.TurnIndex, generation
	}
	if !interactive {
		data["sessionKind"] = engine.ConversationKindGroupResolution
		data["groupRunId"] = nodeExec.LLMConversation[engine.ConversationKeyGroupRunID]
	}
	return engine.Event{
		Type:      engine.EventTypeInteractiveHistory,
		Timestamp: time.Now().UTC(),
		Data:      data,
	}, true
}

func isGroupNode(snapshot map[string]any, nodeID string) bool {
	node, err := engine.FindNodeByID(snapshot, nodeID)
	return err == nil && node.Type == workflow.NodeTypeParallelGroup
}
