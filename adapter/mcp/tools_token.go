package mcp

import (
	"context"
	"errors"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
)

// RegisterTokenTools registers the personal-API-token tools. token_create
// returns the plaintext arb_... exactly once; token_list/token_revoke never
// expose secret material. Every operation is scoped by the service to the
// calling user's identity. Results are the REST bodies of POST /tokens,
// GET /tokens and DELETE /tokens/{id}?result=json.
// DEP-TOKEN-POLICY (owner decision 2026-12-04): retained MCP tools, compared
// with REST; the arb CLI permanently has no token command (spec non-goal).
func RegisterTokenTools(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("token_create",
			gomcp.WithDescription("Mint a personal API token for the calling user. The plaintext arb_... is returned ONCE and never recoverable."),
			gomcp.WithString("label", gomcp.Required(), gomcp.Description("Human label to tell tokens apart")),
		),
		tokenCreateHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("token_list",
			gomcp.WithDescription("List the calling user's tokens (metadata only; never returns the secret or hash)."),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		tokenListHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("token_revoke",
			gomcp.WithDescription("Revoke (delete) one of the calling user's tokens by id."),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Token id")),
		),
		tokenRevokeHandler(srv),
	)
}

// tokenToolError mirrors adapter/http/token_handler.go:writeTokenError.
func tokenToolError(err error) *gomcp.CallToolResult {
	switch {
	case errors.Is(err, identity.ErrInvalidLabel):
		return ToolErrorCode("INVALID_LABEL", "label is required")
	case errors.Is(err, identity.ErrUnauthenticated):
		return ToolErrorCode("UNAUTHENTICATED", "authentication required")
	case errors.Is(err, identity.ErrNotFound):
		return ToolErrorCode("NOT_FOUND", "token not found")
	default:
		return adminInternalError("INTERNAL", "token operation failed: "+err.Error())
	}
}

func tokenCreateHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.Tokens == nil {
			return unavailable("token service"), nil
		}
		label, _ := request.GetArguments()["label"].(string)
		plaintext, tok, err := srv.deps.Tokens.Mint(ctx, label)
		if err != nil {
			return tokenToolError(err), nil
		}
		// The plaintext is returned EXACTLY ONCE here; it is never logged and
		// never echoed by token_list.
		return MarshalResult(apimap.TokenCreated(*tok, plaintext))
	}
}

func tokenListHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		window, err := apimap.ParseWindowArgs(request.GetArguments())
		if err != nil {
			return ToolError(err), nil
		}
		if srv.deps.Tokens == nil {
			return unavailable("token service"), nil
		}
		toks, err := srv.deps.Tokens.List(ctx)
		if err != nil {
			return tokenToolError(err), nil
		}
		// Window the domain list after the service's visibility scoping, as
		// REST does; apimap.Tokens never returns nil (encodes as []).
		return MarshalResult(apimap.Tokens(apimap.WindowTokens(toks, window)))
	}
}

func tokenRevokeHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		if srv.deps.Tokens == nil {
			return unavailable("token service"), nil
		}
		if err := srv.deps.Tokens.Revoke(ctx, id); err != nil {
			return tokenToolError(err), nil
		}
		return MarshalResult(apidto.IDStatusResult{Status: "revoked", ID: id.String()})
	}
}
