package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
)

// RegisterInstanceTools registers all instance management tools with the server.
// Every tool returns the canonical REST body (adapter/apidto) of its parity row.
func RegisterInstanceTools(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("instance_list",
			gomcp.WithDescription("List workflow instances with optional filters (same rows and fields as GET /api/v1/instances; runs you dismissed are omitted unless includeDismissed is true)"),
			gomcp.WithString("state", gomcp.Description("Filter by state (queued, running, waiting, completed, failed, cancelled, paused)")),
			gomcp.WithString("workflowName", gomcp.Description("Filter by workflow name")),
			gomcp.WithString("parent", gomcp.Description(
				"Narrow by position in the spawn hierarchy: omit for all runs, "+
					"\"roots\" for top-level runs only, or an instance UUID for that run's children")),
			gomcp.WithNumber("limit", gomcp.Description("Maximum rows to return (default 500, maximum 500)")),
			gomcp.WithNumber("offset", gomcp.Description("Rows to skip, for paging past the limit")),
			gomcp.WithBoolean("includeDismissed", gomcp.Description("Include runs you dismissed (default false)")),
		),
		instanceListHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("instance_get",
			gomcp.WithDescription("Get a workflow instance by ID (same body as GET /api/v1/instances/{id})"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
		),
		instanceGetHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("instance_trigger",
			gomcp.WithDescription("Trigger a new workflow instance; returns {instanceId, state} where state is running or queued"),
			gomcp.WithString("workflowName", gomcp.Required(), gomcp.Description("Name of the workflow to trigger")),
			gomcp.WithString("variables", gomcp.Description("JSON-encoded variables map")),
			gomcp.WithString("priority", gomcp.Description("Priority: high, normal (default), or low")),
			gomcp.WithString("department", gomcp.Description("Optional: stamp the run under one of your departments (must be one you belong to)")),
		),
		instanceTriggerHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("instance_pause",
			gomcp.WithDescription("Pause a running or waiting workflow instance"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
			gomcp.WithString("hold", gomcp.Description("Optional hold key carried by this pause; resume with the same key")),
		),
		instancePauseHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("instance_resume",
			gomcp.WithDescription("Resume a paused workflow instance"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
			gomcp.WithString("hold", gomcp.Description("Optional hold key; when supplied, resume only if the current pause carries this key (omit to lift any pause)")),
		),
		instanceResumeHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("instance_cancel",
			gomcp.WithDescription("Cancel a workflow instance; returns the status and the state it ended in"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
		),
		instanceCancelHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("instance_retry",
			gomcp.WithDescription("Retry a failed workflow instance with optional variable edits"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
			gomcp.WithString("variables", gomcp.Description("JSON-encoded variable edits")),
		),
		instanceRetryHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("instance_rerun",
			gomcp.WithDescription("Re-run a finished workflow instance as a new instance; returns {instanceId, state}"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
		),
		instanceRerunHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("instance_set_priority",
			gomcp.WithDescription("Change the priority of a queued or waiting workflow instance"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
			gomcp.WithString("priority", gomcp.Required(), gomcp.Description("Priority: high, normal, or low")),
		),
		instanceSetPriorityHandler(srv),
	)
}

// instanceInternalError answers a failure that REST reports as 500
// INTERNAL_ERROR whatever its sentinel (the handler-local REST mappings of the
// list, the single-instance reads and trigger). Only status, code and the static
// operation are logged; arbitrary error detail can carry credentials and is
// never logged or returned.
func instanceInternalError(op string, err error) *gomcp.CallToolResult {
	slog.Error("internal server error", "status", 500, "code", "INTERNAL_ERROR", "op", op)
	return ToolErrorCode("INTERNAL_ERROR", sanitizedInternalMessage)
}

// instanceReadError mirrors the REST read handlers (GET /instances/{id} and
// its trace, variables and interventions sub-resources): instance.ErrNotFound
// (missing or invisible to the caller) is 404 NOT_FOUND, anything else is 500.
func instanceReadError(op string, err error, notFoundMessage string) *gomcp.CallToolResult {
	if errors.Is(err, instance.ErrNotFound) {
		return ToolErrorCode("NOT_FOUND", notFoundMessage)
	}
	return instanceInternalError(op, err)
}

// triggerToolError mirrors REST WorkflowHandler.Trigger, which maps errors
// locally rather than through the shared classifier. The 4xx texts below are
// returned verbatim by REST too; the 5xx fallback is sanitized like WriteError.
func triggerToolError(err error) *gomcp.CallToolResult {
	switch {
	case errors.Is(err, workflow.ErrMutationPending):
		return ToolErrorCode("UNAVAILABLE", "workflow destination is awaiting durable mutation recovery; retry shortly")
	case errors.Is(err, workflow.ErrNotFound):
		return ToolErrorCode("NOT_FOUND", "workflow not found")
	case errors.Is(err, provider.ErrSecondModelFamilyRequired):
		return ToolErrorCode(apimap.Classify(err).Code, provider.ErrSecondModelFamilyRequired.Error())
	case errors.Is(err, engine.ErrInvalidDepartmentOverride):
		return badRequest("invalid department: " + err.Error())
	case errors.Is(err, engine.ErrGroupExecutionUnsupported):
		// A capability refusal naming the parallel_group node: client-facing,
		// and REST returns this 422 text verbatim.
		detail := err.Error()
		return ToolErrorCode("UNSUPPORTED_NODE_TYPE", detail)
	case strings.Contains(err.Error(), "missing required input"):
		return badRequest(err.Error())
	default:
		return instanceInternalError("trigger workflow", err)
	}
}

func instanceListHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.InstanceList == nil {
			return unavailable("instance list"), nil
		}
		args := request.GetArguments()

		var req engine.InstanceListRequest
		if s, _ := args["state"].(string); s != "" {
			st := instance.State(s)
			req.State = &st
		}
		if wn, _ := args["workflowName"].(string); wn != "" {
			req.WorkflowName = &wn
		}
		// Same shared parser and the same code as REST GET /instances?parent=…;
		// a malformed selector is an error, never a silent unfiltered list.
		parentRaw, _ := args["parent"].(string)
		scope, parentID, perr := instance.ParseParentScope(parentRaw)
		if perr != nil {
			return ToolErrorCode("INVALID_PARENT", `invalid parent selector: expected "roots" or an instance UUID`), nil
		}
		req.ParentScope = scope
		req.ParentInstanceID = parentID
		// Window semantics are REST's: a non-positive limit means the shared
		// 500-row window; larger limits are clamped by the query.
		if v, ok := args["limit"].(float64); ok && v > 0 {
			req.Limit = int(v)
		}
		if v, ok := args["offset"].(float64); ok && v > 0 {
			req.Offset = int(v)
		}
		if v, ok := args["includeDismissed"].(bool); ok {
			req.IncludeDismissed = v
		}

		page, err := srv.deps.InstanceList.List(ctx, req)
		if err != nil {
			if errors.Is(err, instance.ErrNotFound) {
				return MarshalResult([]apidto.EnrichedInstanceListItem{})
			}
			return instanceInternalError("list instances", err), nil
		}
		// Same row projection as REST GET /instances (phase 1 task 3):
		// submitter identity revealed only to the owner or an admin.
		out := make([]apidto.EnrichedInstanceListItem, 0, len(page.Items))
		for _, item := range page.Items {
			out = append(out, apimap.EnrichedListItem(ctx, item.Summary, item.Dismissed))
		}
		return MarshalResult(out)
	}
}

func instanceGetHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		notFound := "instance not found: " + id.String()
		inst, err := srv.deps.Engine.GetInstance(ctx, id)
		if err != nil {
			return instanceReadError("get instance", err, notFound), nil
		}
		if inst == nil {
			return ToolErrorCode("NOT_FOUND", notFound), nil
		}
		// apimap.Instance never carries the webhook secret hash; the token is
		// exposed only as webhookUrl, as in REST.
		out := apimap.Instance(inst)
		parentID, err := apimap.VisibleParentID(ctx, srv.deps.Engine, inst)
		if err != nil {
			return instanceInternalError("get instance parent", err), nil
		}
		out.ParentInstanceID = parentID
		var layouts apimap.InstanceLayoutSource
		if srv.deps.Layouts != nil {
			layouts = srv.deps.Layouts // avoid a typed-nil interface
		}
		out.Layout = apimap.LayoutView(apimap.InstanceLayout(ctx, layouts, inst))
		return MarshalResult(out)
	}
}

func instanceTriggerHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		wfName, _ := args["workflowName"].(string)
		if wfName == "" {
			return badRequest("workflowName is required"), nil
		}
		if !safeWorkflowName(wfName) {
			return ToolErrorCode("NOT_FOUND", "workflow not found: "+wfName), nil
		}

		var vars map[string]any
		if raw, _ := args["variables"].(string); raw != "" {
			if err := json.Unmarshal([]byte(raw), &vars); err != nil {
				return badRequest("invalid variables JSON: " + err.Error()), nil
			}
		}

		priority, _ := args["priority"].(string)
		// Absent means normal, and so does whitespace-only: the engine and REST
		// treat both alike, so MCP must not refuse what they accept.
		if strings.TrimSpace(priority) == "" {
			priority = string(instance.PriorityNormal)
		}
		// DEP-TRIGGER-PRIORITY (owner decision 2026-12-04): REST rejects the same
		// input with the same 400 BAD_REQUEST via instance.ValidatePriority
		// (phase 2 task 15). Keep the invalid-priority parity case enabled.
		if err := instance.ValidatePriority(priority); err != nil {
			return badRequest(err.Error()), nil
		}

		department, _ := args["department"].(string)

		id, started, err := srv.deps.Engine.TriggerWithDepartment(ctx, wfName, vars, priority, department)
		if err != nil {
			return triggerToolError(err), nil
		}
		state := "queued"
		if started {
			state = "running"
		}
		return MarshalResult(apidto.TriggerResult{InstanceID: id.String(), State: state})
	}
}

func instancePauseHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		args := request.GetArguments()
		if raw, present := args["hold"]; present {
			hold, _ := raw.(string)
			if hold == "" {
				return badRequest("hold must not be empty"), nil
			}
			if err := srv.deps.Engine.PauseHold(ctx, id, hold); err != nil {
				return ToolError(err), nil
			}
		} else if err := srv.deps.Engine.Pause(ctx, id); err != nil {
			return ToolError(err), nil
		}
		return MarshalResult(apidto.StatusResult{Status: "paused"})
	}
}

func instanceResumeHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		args := request.GetArguments()
		if raw, present := args["hold"]; present {
			hold, _ := raw.(string)
			if hold == "" {
				return badRequest("hold must not be empty"), nil
			}
			if err := srv.deps.Engine.ResumeHold(ctx, id, hold); err != nil {
				return ToolError(err), nil
			}
		} else if err := srv.deps.Engine.Resume(ctx, id); err != nil {
			return ToolError(err), nil
		}
		return MarshalResult(apidto.StatusResult{Status: "resumed"})
	}
}

func instanceCancelHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		if err := srv.deps.Engine.Cancel(ctx, id); err != nil {
			return ToolError(err), nil
		}
		// A terminal parent is not reopened; only its descendants are stopped, so
		// report the state the instance actually ended in (REST does the same).
		resp := apidto.StatusResult{Status: "cancel_requested"}
		if inst, err := srv.deps.Engine.GetInstance(ctx, id); err == nil && inst != nil {
			resp.Status = instance.CancelStatus(inst.State)
			resp.State = string(inst.State)
		}
		return MarshalResult(resp)
	}
}

func instanceRetryHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		args := request.GetArguments()
		var vars map[string]any
		if raw, _ := args["variables"].(string); raw != "" {
			if err := json.Unmarshal([]byte(raw), &vars); err != nil {
				return badRequest("invalid variables JSON: " + err.Error()), nil
			}
		}
		if err := srv.deps.Engine.Retry(ctx, id, vars); err != nil {
			return ToolError(err), nil
		}
		return MarshalResult(apidto.StatusResult{Status: "retrying"})
	}
}

func instanceRerunHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		newID, err := srv.deps.Engine.Rerun(ctx, id)
		if err != nil {
			return ToolError(err), nil
		}
		return MarshalResult(apidto.RerunResult{InstanceID: newID.String(), State: "running"})
	}
}

func instanceSetPriorityHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		args := request.GetArguments()
		priority, _ := args["priority"].(string)
		if priority == "" {
			return badRequest("priority is required"), nil
		}
		if err := instance.ValidatePriority(priority); err != nil {
			return badRequest("invalid priority: must be high, normal, or low"), nil
		}
		if err := srv.deps.Engine.SetPriority(ctx, id, priority); err != nil {
			return ToolError(err), nil
		}
		return MarshalResult(apidto.StatusResult{Status: "priority_updated"})
	}
}
