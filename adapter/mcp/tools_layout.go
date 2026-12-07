package mcp

import (
	"context"
	"errors"
	"fmt"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/workflow"
)

// RegisterLayoutTools registers the arrangement retry tools. Both route through
// Deps.Layouts, the same authorized seam as the HTTP retry endpoints.
func RegisterLayoutTools(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("workflow_layout_retry",
			gomcp.WithDescription("Retry automatic arrangement and readability review for a workflow's CURRENT saved revision. "+
				"Allowed when the arrangement failed or needs attention (or was never recorded); returns immediately with the new job generation. "+
				"Requires the same permission as editing the workflow."),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
			gomcp.WithString("expectedRevision", gomcp.Required(), gomcp.Description(
				"The saved revision being retried (workflow_get presentation.revision). A stale value is rejected so a concurrent save is never retried by mistake.")),
		),
		workflowLayoutRetryHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("instance_layout_retry",
			gomcp.WithDescription("Retry automatic arrangement for the HISTORICAL saved revision a workflow instance ran from. "+
				"Never touches the current workflow or the instance's execution. Requires owner, department-lead or admin access to the instance."),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
			gomcp.WithString("expectedRevision", gomcp.Required(), gomcp.Description(
				"The saved revision captured in the instance's workflow snapshot (workflowSnapshot.presentation.revision).")),
		),
		instanceLayoutRetryHandler(srv),
	)
}

func workflowLayoutRetryHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, refused := workflowNameArg(args)
		if refused != nil {
			return refused, nil
		}
		expected, _ := args["expectedRevision"].(string)
		if expected == "" {
			return badRequest("expectedRevision is required"), nil
		}
		svc := layoutService(srv)
		if svc == nil {
			return ToolErrorCode("UNAVAILABLE", layoutServiceNotConfigured), nil
		}
		ack, err := svc.RetryWorkflow(ctx, name, expected)
		if err != nil {
			return layoutToolError("workflow", name, expected, err), nil
		}
		return MarshalResult(apimap.LayoutRetryAck(ack))
	}
}

func instanceLayoutRetryHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, refused := uuidArg(request, "id")
		if refused != nil {
			return refused, nil
		}
		expected, _ := request.GetArguments()["expectedRevision"].(string)
		if expected == "" {
			return badRequest("expectedRevision is required"), nil
		}
		svc := layoutService(srv)
		if svc == nil {
			return ToolErrorCode("UNAVAILABLE", layoutServiceNotConfigured), nil
		}
		ack, err := svc.RetryInstance(ctx, id, expected)
		if err != nil {
			return layoutToolError("instance", id.String(), expected, err), nil
		}
		return MarshalResult(apimap.LayoutRetryAck(ack))
	}
}

// layoutToolError mirrors REST writeLayoutError's precedence and codes. The
// not-found wording is identical for absent and inaccessible subjects.
func layoutToolError(kind, subject, expected string, err error) *gomcp.CallToolResult {
	switch {
	case errors.Is(err, workflow.ErrNotFound), errors.Is(err, instance.ErrNotFound):
		return ToolErrorCode("NOT_FOUND", kind+" not found: "+subject)
	case errors.Is(err, identity.ErrUnauthenticated):
		return ToolError(err)
	case errors.Is(err, identity.ErrForbidden), errors.Is(err, workflow.ErrUnauthorized), errors.Is(err, instance.ErrForbidden):
		return ToolErrorCode("FORBIDDEN", "not authorized: "+subject)
	case errors.Is(err, workflow.ErrSharedReadOnly):
		return ToolErrorCode("CONFLICT", "workflow is shared and read-only: "+subject)
	case errors.Is(err, layout.ErrRevisionConflict):
		return ToolErrorCode("CONFLICT", fmt.Sprintf("layout revision conflict: expected %s is not current", expected))
	case errors.Is(err, layout.ErrRetryConflict):
		return ToolErrorCode("CONFLICT", "layout is not eligible for retry")
	case errors.Is(err, layout.ErrLegacyRevision):
		return ToolErrorCode("CONFLICT", "layout revision has no arrangement request (saved before automatic arrangement); save the workflow to arrange it")
	case errors.Is(err, workflow.ErrMutationPending):
		return mutationPending(err)
	case errors.Is(err, layout.ErrStoreUnavailable):
		return ToolErrorCode("UNAVAILABLE", "layout status store unavailable; retry later")
	}
	return ToolError(err)
}

// layoutService returns the injected layout query seam, or nil.
func layoutService(srv *Server) LayoutQueryService {
	if srv.deps == nil {
		return nil
	}
	return srv.deps.Layouts
}
