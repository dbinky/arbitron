package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// RegisterInteractiveTools registers all interactive session tools with the server.
func RegisterInteractiveTools(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("interactive_send_message",
			gomcp.WithDescription("Send a user message to an active interactive session and wait for the assistant's completed turn. "+
				"Returns that turn's captured result (turnId, instanceId, nodeId, status, reply, sessionCompleted, output, createdAt, completedAt) — "+
				"the same JSON as GET /api/v1/instances/{id}/interact/turns/{turnId}. A failed turn is a tool error carrying the turn's error code."),
			gomcp.WithString("instanceId", gomcp.Required(), gomcp.Description("Instance UUID")),
			gomcp.WithString("content", gomcp.Required(), gomcp.Description("User message content")),
		),
		interactiveSendMessageHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("interactive_end_session",
			gomcp.WithDescription("End an interactive session early (user-initiated). Returns {\"output\": …}, the session's captured output."),
			gomcp.WithString("instanceId", gomcp.Required(), gomcp.Description("Instance UUID")),
		),
		interactiveEndSessionHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("interactive_get_history",
			gomcp.WithDescription("Retrieve the current interactive conversation (instanceId, nodeId, conversation), including a parallel-group conflict-resolution session"),
			gomcp.WithString("instanceId", gomcp.Required(), gomcp.Description("Instance UUID")),
		),
		interactiveGetHistoryHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("interactive_abandon_session",
			gomcp.WithDescription("Abandon a parallel-group conflict-resolution session: roll back the gather and continue on failure. Only valid while resolving group conflicts. Use interactive_end_session for ordinary sessions; ending group resolution means finish and verify, not abandon."),
			gomcp.WithString("instanceId", gomcp.Required(), gomcp.Description("Instance UUID of the parent waiting at the parallel_group node")),
		),
		interactiveAbandonSessionHandler(srv),
	)
}

// sanitizedInternal logs a server-side failure and reports the sanitized
// INTERNAL_ERROR, the message REST WriteError sends for a 500. Arbitrary
// provider/storage detail never enters the logger.
func sanitizedInternal(err error) *gomcp.CallToolResult {
	slog.Error("internal server error", "status", 500, "code", "INTERNAL_ERROR")
	return ToolErrorCode("INTERNAL_ERROR", sanitizedInternalMessage)
}

// turnFailure reports a turn that was accepted and then failed. Its code and
// message are the client-safe values the turn store captured through
// engine.ClassifyTurnFailure — the same error object
// GET /instances/{id}/interact/turns/{turnId} returns — so no raw provider
// text reaches the client here.
func turnFailure(turn instance.InteractiveTurn) *gomcp.CallToolResult {
	code, message := turn.ErrorCode, turn.ErrorMessage
	if code == "" {
		code = "INTERNAL_ERROR"
	}
	if message == "" {
		message = "interactive turn failed"
	}
	return ToolErrorCode(code, message)
}

// endSessionError mirrors the documented local override of REST
// POST /instances/{id}/interact/end (adapter/http/interactive_handler.go:
// InteractiveHandler.EndSession): not-found, not-waiting and a turn in flight
// (owner decision 2026-12-09, G-10: CONFLICT, as abandon) are client errors
// there; every other failure is a sanitized INTERNAL_ERROR.
func endSessionError(err error) *gomcp.CallToolResult {
	switch {
	case errors.Is(err, instance.ErrNotFound):
		return ToolErrorCode("NOT_FOUND", "instance not found")
	case errors.Is(err, instance.ErrNotInteractiveWait):
		return ToolErrorCode("CONFLICT", "no active interactive session")
	case errors.Is(err, instance.ErrInteractiveTurnInProgress):
		return ToolErrorCode("CONFLICT", "a turn is in progress; wait for the current response")
	default:
		return sanitizedInternal(err)
	}
}

// abandonSessionError mirrors REST POST /instances/{id}/interactive/abandon
// (InteractiveHandler.AbandonSession), whose documented override reports a
// non-resolution session and a non-waiting run as CONFLICT.
func abandonSessionError(err error) *gomcp.CallToolResult {
	switch {
	case errors.Is(err, instance.ErrNotFound):
		return ToolErrorCode("NOT_FOUND", "instance not found")
	case errors.Is(err, instance.ErrForbidden):
		return ToolErrorCode("FORBIDDEN", "not allowed to abandon this session")
	case errors.Is(err, engine.ErrNotResolutionSession):
		return ToolErrorCode("CONFLICT", "abandon is only available for gather conflict-resolution sessions; use interactive_end_session for an ordinary interactive session")
	case errors.Is(err, instance.ErrNotInteractiveWait):
		return ToolErrorCode("CONFLICT", "no active interactive session")
	case errors.Is(err, instance.ErrInteractiveTurnInProgress):
		return ToolErrorCode("CONFLICT", "a turn is in progress; wait for the current response")
	default:
		return sanitizedInternal(err)
	}
}

func interactiveAbandonSessionHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps == nil || srv.deps.ConversationHandler == nil {
			return unavailable("interactive sessions"), nil
		}
		id, refused := uuidArg(request, "instanceId")
		if refused != nil {
			return refused, nil
		}
		if err := srv.deps.ConversationHandler.AbandonSession(ctx, id); err != nil {
			return abandonSessionError(err), nil
		}
		return MarshalResult(apidto.InteractiveAbandonResult{Status: "abandoned", InstanceID: id.String()})
	}
}

func interactiveSendMessageHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps == nil || srv.deps.InteractiveTurns == nil {
			return unavailable("interactive sessions"), nil
		}
		id, refused := uuidArg(request, "instanceId")
		if refused != nil {
			return refused, nil
		}
		content, ok := request.GetArguments()["content"].(string)
		if !ok {
			return badRequest("content is required"), nil
		}

		// The shared synchronous turn operation runs the turn and returns the
		// result it captured for THIS turn before releasing the turn guard; it is
		// never re-read from the latest node history.
		turn, err := srv.deps.InteractiveTurns.SendMessageSync(ctx, id, content)
		if turn.Status == instance.TurnFailed {
			return turnFailure(turn), nil
		}
		if err != nil {
			return ToolError(err), nil
		}
		if turn.Status != instance.TurnCompleted {
			return sanitizedInternal(fmt.Errorf("interactive turn %s for instance %s returned in status %q", turn.ID, id, turn.Status)), nil
		}
		return MarshalResult(apimap.InteractiveTurnResult(turn))
	}
}

func interactiveEndSessionHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps == nil || srv.deps.ConversationHandler == nil {
			return unavailable("interactive sessions"), nil
		}
		id, refused := uuidArg(request, "instanceId")
		if refused != nil {
			return refused, nil
		}
		output, err := srv.deps.ConversationHandler.EndSession(ctx, id)
		if err != nil {
			return endSessionError(err), nil
		}
		if output == nil {
			output = map[string]any{}
		}
		return MarshalResult(apidto.InteractiveEndResult{Output: output})
	}
}

func interactiveGetHistoryHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps == nil || srv.deps.InteractiveTurns == nil {
			return unavailable("interactive sessions"), nil
		}
		id, refused := uuidArg(request, "instanceId")
		if refused != nil {
			return refused, nil
		}
		// Visibility (owner, admin, public-run readers, permitted department
		// peers) and the session-record choice, group resolution included, live
		// in the shared service REST uses.
		history, err := srv.deps.InteractiveTurns.History(ctx, id)
		if err != nil {
			return ToolError(err), nil
		}
		return MarshalResult(apimap.InteractiveHistory(history))
	}
}
