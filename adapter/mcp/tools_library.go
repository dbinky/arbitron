package mcp

import (
	"context"
	"fmt"

	gomcp "github.com/mark3labs/mcp-go/mcp"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/workflow"
)

// routeLibrary adapts workflow.RouteLibrary to a tool result. It returns
// (true, nil) for the @lib library, (false, result) when the call is refused
// up front, and (false, nil) for an ordinary workflow call. The rule and its
// texts live in the domain so REST and MCP cannot drift.
func routeLibrary(name, scope string) (bool, *gomcp.CallToolResult) {
	isLib, err := workflow.RouteLibrary(name, scope)
	if err != nil {
		return false, gomcp.NewToolResultError(err.Error())
	}
	return isLib, nil
}

// parseLibScope maps the scope argument to a workflow.Scope (shared rule).
func parseLibScope(ctx context.Context, raw string) (scope workflow.Scope, isDefault bool, err error) {
	return workflow.ParseLibraryScope(ctx, raw)
}

func scopeLabel(s workflow.Scope) string { return workflow.LibraryScopeLabel(s) }

// libToolError maps a library service error to a sanitized tool error.
func libToolError(op, p string, err error) *gomcp.CallToolResult {
	return gomcp.NewToolResultError(apimap.LibraryErrorMessage(op, p, err))
}

func libraryListHandler(ctx context.Context, srv *Server, rawScope string, window apimap.Window) (*gomcp.CallToolResult, error) {
	if _, _, err := parseLibScope(ctx, rawScope); err != nil {
		return gomcp.NewToolResultError(err.Error()), nil
	}
	listing, err := workflowSvc(srv).LibraryList(ctx)
	if err != nil {
		return libToolError("list", "", err), nil
	}
	listing.Private = apimap.ApplyWindow(listing.Private, window)
	listing.Shared = apimap.ApplyWindow(listing.Shared, window)
	if listing.Private == nil {
		listing.Private = []string{}
	}
	if listing.Shared == nil {
		listing.Shared = []string{}
	}
	return MarshalResult(listing)
}

func libraryReadHandler(ctx context.Context, srv *Server, rawScope, p string) (*gomcp.CallToolResult, error) {
	if p == "" {
		return gomcp.NewToolResultError("path is required"), nil
	}
	scope, isDefault, err := parseLibScope(ctx, rawScope)
	if err != nil {
		return gomcp.NewToolResultError(err.Error()), nil
	}
	var exact *workflow.Scope
	if !isDefault {
		exact = &scope
	}
	content, err := workflowSvc(srv).LibraryRead(ctx, exact, p)
	if err != nil {
		return libToolError("read", p, err), nil
	}
	return gomcp.NewToolResultText(string(content)), nil
}

func libraryWriteHandler(ctx context.Context, srv *Server, args map[string]any, rawScope, p string) (*gomcp.CallToolResult, error) {
	if p == "" {
		return gomcp.NewToolResultError("path is required"), nil
	}
	rawContent, hasContent := args["content"]
	if !hasContent {
		return gomcp.NewToolResultError("content is required"), nil
	}
	content, isString := rawContent.(string)
	if !isString {
		return gomcp.NewToolResultError("content must be a string"), nil
	}
	if len(content) > maxWriteFileContentBytes {
		return gomcp.NewToolResultError(fmt.Sprintf("content too large: %d bytes exceeds %d byte limit", len(content), maxWriteFileContentBytes)), nil
	}
	scope, _, err := parseLibScope(ctx, rawScope)
	if err != nil {
		return gomcp.NewToolResultError(err.Error()), nil
	}
	if err := workflowSvc(srv).LibraryWrite(ctx, scope, p, []byte(content)); err != nil {
		return libToolError("write", p, err), nil
	}
	return MarshalResult(map[string]string{"status": "written", "name": workflow.LibraryRefName, "scope": scopeLabel(scope), "path": p})
}

func libraryDeleteHandler(ctx context.Context, srv *Server, rawScope, p string) (*gomcp.CallToolResult, error) {
	if p == "" {
		return gomcp.NewToolResultError("path is required"), nil
	}
	scope, _, err := parseLibScope(ctx, rawScope)
	if err != nil {
		return gomcp.NewToolResultError(err.Error()), nil
	}
	if err := workflowSvc(srv).LibraryDelete(ctx, scope, p); err != nil {
		return libToolError("delete", p, err), nil
	}
	return MarshalResult(map[string]string{"status": "deleted", "name": workflow.LibraryRefName, "scope": scopeLabel(scope), "path": p})
}
