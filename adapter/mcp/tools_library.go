package mcp

import (
	"context"
	"errors"
	"fmt"

	gomcp "github.com/mark3labs/mcp-go/mcp"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/workflow"
)

// libraryRouteError reports a refused workflow.RouteLibrary decision. The
// domain error already carries the caller-facing text (`"@LIB" is reserved;
// use @lib`, `scope is only valid with name @lib`); REST routeLibraryRequest
// prints the same text with the same classifier code (phase 2 task 7).
func libraryRouteError(err error) *gomcp.CallToolResult {
	return classifiedToolError(err, err.Error())
}

// libraryScopeError reports a refused workflow.ParseLibraryScope: an unknown
// scope (`invalid scope "x": use "private" or "shared"`, BAD_REQUEST) or a
// missing identity (UNAUTHENTICATED). The domain error text is the message.
func libraryScopeError(err error) *gomcp.CallToolResult {
	return classifiedToolError(err, err.Error())
}

// libToolError maps a library service error to a coded tool error. The
// message is apimap.LibraryErrorMessage, which REST writeLibraryError also
// prints, so it never carries a server path. ErrLibraryUnavailable is 503 and
// keeps its fixed text, as the MCP tool always did.
func libToolError(op, p string, err error) *gomcp.CallToolResult {
	if errors.Is(err, workflow.ErrLibraryUnavailable) {
		return ToolErrorCode("UNAVAILABLE", apimap.LibraryErrorMessage(op, p, err))
	}
	return classifiedToolError(err, apimap.LibraryErrorMessage(op, p, err))
}

func libraryListHandler(ctx context.Context, srv *Server, rawScope string, window apimap.Window) (*gomcp.CallToolResult, error) {
	if _, _, err := workflow.ParseLibraryScope(ctx, rawScope); err != nil {
		return libraryScopeError(err), nil
	}
	listing, err := workflowSvc(srv).LibraryList(ctx)
	if err != nil {
		return libToolError("list", "", err), nil
	}
	out := apimap.LibraryListing(listing)
	out.Private = apimap.ApplyWindow(out.Private, window)
	out.Shared = apimap.ApplyWindow(out.Shared, window)
	return MarshalResult(out)
}

func libraryReadHandler(ctx context.Context, srv *Server, rawScope, p string) (*gomcp.CallToolResult, error) {
	if p == "" {
		return badRequest("path is required"), nil
	}
	scope, isDefault, err := workflow.ParseLibraryScope(ctx, rawScope)
	if err != nil {
		return libraryScopeError(err), nil
	}
	var exact *workflow.Scope
	if !isDefault {
		exact = &scope
	}
	content, err := workflowSvc(srv).LibraryRead(ctx, exact, p)
	if err != nil {
		return libToolError("read", p, err), nil
	}
	// REST GET /workflows/@lib/files/*?result=json: scope only for an explicit scope.
	out := apidto.FileContent{Workflow: workflow.LibraryRefName, Path: p, Content: string(content)}
	if !isDefault {
		out.Scope = workflow.LibraryScopeLabel(scope)
	}
	return MarshalResult(out)
}

func libraryWriteHandler(ctx context.Context, srv *Server, args map[string]any, rawScope, p string) (*gomcp.CallToolResult, error) {
	if p == "" {
		return badRequest("path is required"), nil
	}
	rawContent, hasContent := args["content"]
	if !hasContent {
		return badRequest("content is required"), nil
	}
	content, isString := rawContent.(string)
	if !isString {
		return badRequest("content must be a string"), nil
	}
	if len(content) > maxWriteFileContentBytes {
		return badRequest(fmt.Sprintf("content too large: %d bytes exceeds %d byte limit", len(content), maxWriteFileContentBytes)), nil
	}
	scope, _, err := workflow.ParseLibraryScope(ctx, rawScope)
	if err != nil {
		return libraryScopeError(err), nil
	}
	if err := workflowSvc(srv).LibraryWrite(ctx, scope, p, []byte(content)); err != nil {
		return libToolError("write", p, err), nil
	}
	// REST PUT /workflows/@lib/files/* without result=json (the jsonBinding row).
	return MarshalResult(apidto.StatusResult{Status: "written"})
}

func libraryDeleteHandler(ctx context.Context, srv *Server, rawScope, p string) (*gomcp.CallToolResult, error) {
	if p == "" {
		return badRequest("path is required"), nil
	}
	scope, _, err := workflow.ParseLibraryScope(ctx, rawScope)
	if err != nil {
		return libraryScopeError(err), nil
	}
	if err := workflowSvc(srv).LibraryDelete(ctx, scope, p); err != nil {
		return libToolError("delete", p, err), nil
	}
	// REST DELETE /workflows/@lib/files/*?result=json: scope is always present.
	return MarshalResult(apidto.FileMutationResult{Status: "deleted", Name: workflow.LibraryRefName, Path: p, Scope: workflow.LibraryScopeLabel(scope)})
}
