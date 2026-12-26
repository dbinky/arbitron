package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
)

const connectionModelsDescription = "List the models available through one connection (admin only), each with its vendor family and KNOWN capabilities: " +
	"task kinds (chat/agent), compatible agent backends (claude-code, opencode, codex, pi), context/output token limits and supported efforts. " +
	"Every capability field is either known (with an evidence reference) or explicitly \"unknown\"; unknown is not a guarantee, and availability in the listing does NOT imply task or backend compatibility. " +
	"Choose the model and the backend explicitly: nothing is recommended or auto-selected. LunaRoute agent profiles must name their backend and use pinned selection. " +
	"family is the model's actual vendor, aliases included: keep doer and judge on different vendors; an \"unresolved\" family is refused. Never returns credentials."

func registerConnectionModelsTool(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("connection_models",
			gomcp.WithDescription(connectionModelsDescription),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Connection name")),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		connectionModelsHandler(srv),
	)
}

func connectionModelsHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ModelDiscovery == nil {
			return unavailable("model discovery"), nil
		}
		args := request.GetArguments()
		name, _ := args["name"].(string)
		if name == "" {
			return badRequest("name is required"), nil
		}
		window, err := apimap.ParseWindowArgs(args)
		if err != nil {
			return inputError(err), nil
		}
		view, err := srv.deps.ModelDiscovery.Discover(ctx, name)
		if err != nil {
			// Arbitrary store/probe errors can contain foreign credentials that a
			// LunaRoute-pattern scrubber cannot recognize. Log only the name.
			connLogger(srv).Warn("connection_models failed", slog.String("connection", name))
			return discoveryErrorResult(name, err), nil
		}
		// Only the model list is windowed, before mapping, as on REST.
		view.Models = apimap.ApplyWindow(view.Models, window)
		return MarshalResult(apimap.DiscoveryView(view))
	}
}

// discoveryErrorResult maps a discovery failure to the coded error REST
// returns. Gateway failures, missing selection ports and unknown errors are
// 5xx on both surfaces and carry only the sanitized text.
func discoveryErrorResult(name string, err error) *gomcp.CallToolResult {
	return providerToolError(err, discoveryErrorMessage(name, err))
}

// discoveryErrorMessage is the static text for a client-error discovery failure.
func discoveryErrorMessage(name string, err error) string {
	switch {
	case errors.Is(err, provider.ErrForbidden):
		return "forbidden: admin only"
	case errors.Is(err, provider.ErrUnauthenticated):
		return "authentication required"
	case errors.Is(err, provider.ErrConnectionNotFound):
		return fmt.Sprintf("connection %q not found", name)
	case errors.Is(err, runner.ErrRunnerInventoryNotReady):
		return "runner inventory not ready"
	case errors.Is(err, provider.ErrLunaRouteStoredCredential):
		return fmt.Sprintf("connection %q: %s", name, provider.ErrLunaRouteStoredCredential.Error())
	case errors.Is(err, provider.ErrLunaRouteEndpoint):
		return fmt.Sprintf("connection %q: %s", name, provider.ErrLunaRouteEndpoint.Error())
	default:
		return fmt.Sprintf("model listing for connection %q failed and the cause is unknown (see server logs)", name)
	}
}
