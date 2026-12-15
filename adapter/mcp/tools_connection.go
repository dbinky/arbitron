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
	"github.com/arbitron/arbitron/domain/provider"
)

// RegisterConnectionTools registers connection CRUD and model discovery. The
// plaintext api_key is accepted only by connection_create / connection_update,
// handed straight to the store (which seals it), and is never echoed in a
// response or logged. Results are the REST shapes (apidto via apimap), whose
// base URLs and URL-valued extras are credential-redacted.
func RegisterConnectionTools(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("connection_create",
			gomcp.WithDescription("Create a model-endpoint connection. The api_key is sealed immediately and never returned or logged."),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Unique connection name (referenced by profiles)")),
			gomcp.WithString("provider", gomcp.Required(), gomcp.Description("Provider id (azure-openai, azure-foundry, openrouter, litellm, lunaroute, ...)")),
			gomcp.WithString("base_url", gomcp.Required(), gomcp.Description("Endpoint base URL (lunaroute: empty or "+provider.LunaRouteHostedRoot+"; the hosted endpoint is the only allowed destination)")),
			gomcp.WithString("api_key", gomcp.Required(), gomcp.Description("Plaintext API key; sealed at rest, never returned or logged (lunaroute: an lr_ key)")),
			gomcp.WithObject("extras", gomcp.Description("Provider extras (e.g. api-version for Azure)")),
		),
		connectionCreateHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("connection_update",
			gomcp.WithDescription("Update a connection's metadata. Omit api_key to preserve the stored key; supply it to re-seal a new one. Switching to or away from lunaroute requires a new key for the destination provider."),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Connection name")),
			gomcp.WithString("provider", gomcp.Required(), gomcp.Description("Provider id")),
			gomcp.WithString("base_url", gomcp.Required(), gomcp.Description("Endpoint base URL")),
			gomcp.WithString("api_key", gomcp.Description("Optional new plaintext API key; omitted preserves the stored key")),
			gomcp.WithObject("extras", gomcp.Description("Provider extras (e.g. api-version for Azure)")),
		),
		connectionUpdateHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("connection_delete",
			gomcp.WithDescription("Delete a connection by name"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Connection name")),
		),
		connectionDeleteHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("connection_get",
			gomcp.WithDescription("Get a connection's metadata. Never returns the api_key."),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Connection name")),
		),
		connectionGetHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("connection_list",
			gomcp.WithDescription("List all connections' metadata. Never returns api_keys."),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		connectionListHandler(srv),
	)
	registerConnectionModelsTool(srv)
}

// connLogger returns the server's logger or the process default. SECURITY: the
// caller logs the connection NAME only, never the api_key or an error chain.
func connLogger(srv *Server) *slog.Logger {
	if srv.deps != nil && srv.deps.Logger != nil {
		return srv.deps.Logger
	}
	return slog.Default()
}

// connErrorResult maps a ConnectionService failure to the coded error REST
// returns for it. Only the in-use refusal carries its own text, as on REST:
// the domain builds it from profile aliases, so the operator sees which
// profiles still reference the connection.
func connErrorResult(action, name string, err error) *gomcp.CallToolResult {
	if errors.Is(err, provider.ErrConnectionInUse) && !errors.Is(err, provider.ErrForbidden) && !errors.Is(err, provider.ErrUnauthenticated) {
		return ToolError(err)
	}
	return providerToolError(err, connErrorMessage(action, name, err))
}

// connErrorMessage is the static, actionable text for a client-error failure.
// It never includes err's text.
func connErrorMessage(action, name string, err error) string {
	switch {
	case errors.Is(err, provider.ErrForbidden):
		return "forbidden: admin only"
	case errors.Is(err, provider.ErrUnauthenticated):
		return "authentication required"
	case errors.Is(err, provider.ErrConnectionExists):
		return fmt.Sprintf("connection %q already exists", name)
	case errors.Is(err, provider.ErrConnectionNotFound):
		return fmt.Sprintf("connection %q not found", name)
	case errors.Is(err, provider.ErrAzureAPIVersionRequired):
		return fmt.Sprintf("connection %q: azure connections require an api-version in extras", name)
	case errors.Is(err, provider.ErrBedrockCredentialsRequired):
		return fmt.Sprintf("connection %q: bedrock connections require region and access-key-id in extras", name)
	case errors.Is(err, provider.ErrBedrockInvalidRegion):
		return fmt.Sprintf("connection %q: bedrock region is not a well-formed AWS region", name)
	case errors.Is(err, provider.ErrInvalidBaseURL):
		return fmt.Sprintf("connection %q: base_url must be an https URL whose host is not loopback, link-local or private", name)
	case errors.Is(err, provider.ErrLunaRouteKeyPrefix):
		return fmt.Sprintf(`connection %q: LunaRoute keys start with "lr_"; keys from other providers are rejected, never forwarded through LunaRoute`, name)
	case errors.Is(err, provider.ErrLunaRouteKeyRequired):
		return fmt.Sprintf("connection %q: supply a LunaRoute lr_ api_key (required on create and when switching an existing connection to lunaroute)", name)
	case errors.Is(err, provider.ErrLunaRouteDestinationKeyRequired):
		return fmt.Sprintf("connection %q: switching away from LunaRoute requires a new api_key for the destination provider", name)
	case errors.Is(err, provider.ErrLunaRouteEndpoint):
		return fmt.Sprintf("connection %q: LunaRoute connections must use the hosted endpoint %s; leave base_url empty or set it to that root", name, provider.LunaRouteHostedRoot)
	case errors.Is(err, provider.ErrRedactedValue):
		return fmt.Sprintf("connection %q: a value is the REDACTED placeholder from a read; resubmit the real value or omit the field", name)
	case errors.Is(err, provider.ErrConnectionChangedConcurrently):
		return fmt.Sprintf("connection %q changed concurrently; re-read it with connection_get and retry", name)
	default:
		return fmt.Sprintf("failed to %s connection %q", action, name)
	}
}

// stringExtras coerces an MCP object argument (map[string]any) into the
// map[string]string the domain Connection carries.
func stringExtras(raw any) (map[string]string, error) {
	if raw == nil {
		return nil, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("extras must be an object")
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("extras value for %q must be a string", k)
		}
		out[k] = s
	}
	return out, nil
}

// connectionCreateResult echoes the created connection exactly as REST does:
// the stored row for LunaRoute (normalized at write: canonical provider, hosted
// root) and the request row otherwise, both through apimap.Connection.
func connectionCreateResult(ctx context.Context, srv *Server, req provider.Connection) (*gomcp.CallToolResult, error) {
	conn := req
	if provider.IsLunaRoute(req.Provider) {
		if stored, err := srv.deps.ConnectionAdmin.Get(ctx, req.Name); err == nil {
			conn = stored
		}
	}
	return MarshalResult(apidto.ConnectionMutation{Status: "created", Connection: apimap.Connection(conn)})
}

func connectionCreateHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ConnectionAdmin == nil {
			return unavailable("connection service"), nil
		}
		args := request.GetArguments()
		name, _ := args["name"].(string)
		if name == "" {
			return badRequest("name is required"), nil
		}
		providerID, _ := args["provider"].(string)
		baseURL, _ := args["base_url"].(string)
		apiKey, _ := args["api_key"].(string)
		if apiKey == "" {
			return badRequest("api_key is required"), nil
		}
		extras, err := stringExtras(args["extras"])
		if err != nil {
			return badRequest(err.Error()), nil
		}

		conn := provider.Connection{Name: name, Provider: providerID, BaseURL: baseURL, Extras: extras}
		// apiKey is consumed only by Create here (sealed immediately); it is never
		// placed in the response or logged.
		if err := srv.deps.ConnectionAdmin.Create(ctx, conn, apiKey); err != nil {
			return connErrorResult("create", name, err), nil
		}
		// SECURITY: log the connection NAME only, never the key.
		connLogger(srv).Info("connection created", slog.String("connection", name), slog.String("provider", providerID))
		return connectionCreateResult(ctx, srv, conn)
	}
}

func connectionUpdateHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ConnectionAdmin == nil {
			return unavailable("connection service"), nil
		}
		args := request.GetArguments()
		name, _ := args["name"].(string)
		if name == "" {
			return badRequest("name is required"), nil
		}
		providerID, _ := args["provider"].(string)
		baseURL, _ := args["base_url"].(string)

		// Optional extras: present -> parse + replace; absent -> nil -> the service
		// preserves the stored extras (so a partial update never blanks the
		// load-bearing non-secret credential metadata and desyncs the sealed key).
		var extrasPtr *map[string]string
		if _, present := args["extras"]; present {
			extras, err := stringExtras(args["extras"])
			if err != nil {
				return badRequest(err.Error()), nil
			}
			if extras == nil {
				extras = map[string]string{}
			}
			extrasPtr = &extras
		}

		// Optional api_key: present -> re-seal; absent -> nil -> preserve stored key.
		var keyPtr *string
		if raw, ok := args["api_key"]; ok {
			if k, ok := raw.(string); ok && k != "" {
				keyPtr = &k
			}
		}

		conn := provider.Connection{Name: name, Provider: providerID, BaseURL: baseURL}
		if err := srv.deps.ConnectionAdmin.UpdatePatch(ctx, conn, extrasPtr, keyPtr); err != nil {
			return connErrorResult("update", name, err), nil
		}
		// SECURITY: log the name and whether a key was rotated, never the key value.
		connLogger(srv).Info("connection updated",
			slog.String("connection", name),
			slog.Bool("key_rotated", keyPtr != nil))
		// Echo the STORED connection, as REST does, so the response reflects the
		// merged extras rather than the request.
		stored, err := srv.deps.ConnectionAdmin.Get(ctx, name)
		if err != nil {
			return connErrorResult("update", name, err), nil
		}
		return MarshalResult(apidto.ConnectionMutation{Status: "updated", Connection: apimap.Connection(stored)})
	}
}

func connectionDeleteHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ConnectionAdmin == nil {
			return unavailable("connection service"), nil
		}
		name, _ := request.GetArguments()["name"].(string)
		if name == "" {
			return badRequest("name is required"), nil
		}
		if err := srv.deps.ConnectionAdmin.Delete(ctx, name); err != nil {
			return connErrorResult("delete", name, err), nil
		}
		connLogger(srv).Info("connection deleted", slog.String("connection", name))
		return MarshalResult(apidto.ConnectionDeleteResult{Status: "deleted", Connection: name})
	}
}

func connectionGetHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ConnectionAdmin == nil {
			return unavailable("connection service"), nil
		}
		name, _ := request.GetArguments()["name"].(string)
		if name == "" {
			return badRequest("name is required"), nil
		}
		conn, err := srv.deps.ConnectionAdmin.Get(ctx, name)
		if err != nil {
			return connErrorResult("get", name, err), nil
		}
		return MarshalResult(apimap.Connection(conn))
	}
}

func connectionListHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ConnectionAdmin == nil {
			return unavailable("connection service"), nil
		}
		// The window is parsed before the service call, as on REST.
		window, err := apimap.ParseWindowArgs(request.GetArguments())
		if err != nil {
			return inputError(err), nil
		}
		conns, err := srv.deps.ConnectionAdmin.List(ctx)
		if err != nil {
			return connErrorResult("list", "", err), nil
		}
		return MarshalResult(apimap.Connections(apimap.ApplyWindow(conns, window)))
	}
}
