package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/workflow"
)

// registerWorkflowGroupTools registers the parallel_group authoring tools. It
// is called from RegisterWorkflowTools so every surface that exposes the
// workflow tools exposes these too. Each handler is a thin delegate to the
// workflow.Service group operations (authorization, validation and atomic
// persistence live there).
func registerWorkflowGroupTools(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("workflow_group_upsert",
			gomcp.WithDescription("Create or revise ONE parallel_group node: all settings, ordered tasks with their inputs, and the success/failure continuation targets. "+
				"Rewrites the group node and all of its outgoing edges atomically and re-validates; nothing is saved when validation fails "+
				`(the tool error then has code GROUP_VALIDATION_FAILED and a second content item {"valid":false,"errors":[...]}). Body nodes and edges INTO the group are authored with workflow_create/workflow_update.`+
				ParallelGroupGuidance),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
			gomcp.WithString("group", gomcp.Required(), gomcp.Description(
				`JSON-encoded group: {"nodeId":"g","label":"...","description":"...","entrypoint":true|false (omit to keep),`+
					`"config":{"form":"branches"|"workflows","tasks":[{"key":"k","entry":"<node id>"} or {"key":"k","workflow":"<name>","inputs":{...}}],`+
					`"completionRule":"all_succeed"|"first_success","unfinishedBehavior":"wait_for_remaining"|"cancel_unfinished"|"finish_independently",`+
					`"gatherMode":"results"|"results_and_files","repoPath":"...","resolverProfile":"<agent profile>","resolverPromptFile":"<file>"},`+
					`"successTarget":"<node id>","failureTarget":"<node id>"}`)),
		),
		workflowGroupUpsertHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_group_get",
			gomcp.WithDescription("Inspect parallel_group nodes (read-only): ordered tasks and config, continuation targets, computed branch-body node ids, nested groups, the enclosing group/task, and advisories. Omit nodeId to list every group in workflow order."),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
			gomcp.WithString("nodeId", gomcp.Description("Group node id; omit to list all groups")),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		workflowGroupGetHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_group_delete",
			gomcp.WithDescription("Delete one parallel_group node and every edge touching it. Returns retainedNodes (former body nodes and continuation targets left in the workflow) so you can reconnect or remove them. Refused, with structured errors, when the deletion would leave another group invalid."),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
			gomcp.WithString("nodeId", gomcp.Required(), gomcp.Description("Group node id to delete")),
		),
		workflowGroupDeleteHandler(srv),
	)
}

func workflowGroupUpsertHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, refused := workflowNameArg(args)
		if refused != nil {
			return refused, nil
		}
		raw, _ := args["group"].(string)
		if raw == "" {
			return badRequest("group is required"), nil
		}
		up, err := decodeGroupUpsert(raw)
		if err != nil {
			return badRequest("invalid group JSON: " + err.Error()), nil
		}
		view, err := workflowSvc(srv).UpsertGroup(ctx, name, up)
		if err != nil {
			return groupToolError(name, err), nil
		}
		return groupViewResult(view)
	}
}

func workflowGroupGetHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, refused := workflowNameArg(args)
		if refused != nil {
			return refused, nil
		}
		window, err := apimap.ParseWindowArgs(args)
		if err != nil {
			return ToolError(err), nil
		}
		nodeID, _ := args["nodeId"].(string)
		if nodeID == "" {
			list, err := workflowSvc(srv).ListGroups(ctx, name)
			if err != nil {
				return groupToolError(name, err), nil
			}
			views, err := apimap.GroupViews(list)
			if err != nil {
				return ToolError(err), nil
			}
			// Like REST ListGroups: window after projection, never null.
			out := apimap.ApplyWindow(views, window)
			if out == nil {
				out = []apidto.GroupView{}
			}
			return MarshalResult(out)
		}
		if args["limit"] != nil || args["offset"] != nil {
			// Phase 2 task 2 mode guard (MCP-only; REST GET …/groups/{nodeId} has no window).
			return badRequest("limit and offset apply only when nodeId is omitted"), nil
		}
		view, err := workflowSvc(srv).GetGroup(ctx, name, nodeID)
		if err != nil {
			return groupToolError(name, err), nil
		}
		return groupViewResult(view)
	}
}

func workflowGroupDeleteHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, refused := workflowNameArg(args)
		if refused != nil {
			return refused, nil
		}
		nodeID, _ := args["nodeId"].(string)
		if nodeID == "" {
			return badRequest("nodeId is required"), nil
		}
		res, err := workflowSvc(srv).DeleteGroup(ctx, name, nodeID)
		if err != nil {
			return groupToolError(name, err), nil
		}
		return MarshalResult(apimap.GroupDeleteResult(res))
	}
}

// groupViewResult projects one group view like REST writeGroupView; a
// projection failure is a sanitized INTERNAL_ERROR.
func groupViewResult(view *workflow.GroupView) (*gomcp.CallToolResult, error) {
	dto, err := apimap.GroupView(view)
	if err != nil {
		return ToolError(err), nil
	}
	return MarshalResult(dto)
}

// decodeGroupUpsert strictly decodes the group argument: unknown fields (a
// typo such as "completion_rule") and trailing data are rejected so the author
// gets actionable feedback instead of a silently ignored setting.
func decodeGroupUpsert(raw string) (workflow.GroupUpsert, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var up workflow.GroupUpsert
	if err := dec.Decode(&up); err != nil {
		return workflow.GroupUpsert{}, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return workflow.GroupUpsert{}, errors.New("unexpected data after the group object")
	}
	return up, nil
}

// groupToolError maps a group-operation error: structured validation failures
// first, then the group sentinels via the shared classifier, then the common
// workflow mapping.
func groupToolError(name string, err error) *gomcp.CallToolResult {
	if res := groupValidationToolError(err); res != nil {
		return res
	}
	switch {
	case errors.Is(err, workflow.ErrGroupUpsertInvalid):
		return classifiedToolError(err, "invalid group: "+err.Error())
	case errors.Is(err, workflow.ErrGroupNotFound):
		// The wrapped message reads `parallel group not found: "<id>" in workflow "<name>"`.
		return ToolError(err)
	}
	return workflowToolError(name, err)
}
