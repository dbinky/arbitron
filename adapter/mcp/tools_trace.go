package mcp

import (
	"context"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apimap"
)

// RegisterTraceTools registers all trace and variable inspection tools with the
// server. Each returns the canonical REST body of its parity row.
func RegisterTraceTools(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("trace_get",
			gomcp.WithDescription("Get all node executions for a workflow instance"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		traceGetHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("trace_get_node",
			gomcp.WithDescription("Get the execution details for a specific node in an instance"),
			gomcp.WithString("instanceId", gomcp.Required(), gomcp.Description("Instance UUID")),
			gomcp.WithString("nodeId", gomcp.Required(), gomcp.Description("Node ID within the workflow")),
		),
		traceGetNodeHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("variables_get",
			gomcp.WithDescription("Get the current variables for a workflow instance"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
		),
		variablesGetHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("variables_history",
			gomcp.WithDescription("Get the variable snapshot history for a workflow instance"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		variablesHistoryHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("trace_interventions",
			gomcp.WithDescription("Get the intervention audit trail (admin actions) for a workflow instance"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Instance UUID")),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		traceInterventionsHandler(srv),
	)
}

func traceGetHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		window, err := apimap.ParseWindowArgs(request.GetArguments())
		if err != nil {
			return ToolError(err), nil
		}
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		execs, err := srv.deps.Engine.GetTrace(ctx, id)
		if err != nil {
			return instanceReadError("get trace", err, "instance not found: "+id.String()), nil
		}
		return MarshalResult(apimap.NodeExecutions(apimap.WindowNodeExecutions(execs, window)))
	}
}

func traceGetNodeHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		instID, bad := uuidArg(request, "instanceId")
		if bad != nil {
			return bad, nil
		}
		nodeID, _ := request.GetArguments()["nodeId"].(string)
		if nodeID == "" {
			return badRequest("nodeId is required"), nil
		}
		notFound := "node execution not found: " + nodeID
		exec, err := srv.deps.Engine.GetNodeTrace(ctx, instID, nodeID)
		if err != nil {
			// Covers both an absent/invisible instance and a missing execution,
			// with REST's node-oriented message.
			return instanceReadError("get node execution", err, notFound), nil
		}
		if exec == nil {
			return ToolErrorCode("NOT_FOUND", notFound), nil
		}
		return MarshalResult(apimap.NodeExecution(exec))
	}
}

func variablesGetHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		vars, err := srv.deps.Engine.GetVariables(ctx, id)
		if err != nil {
			return instanceReadError("get variables", err, "instance not found: "+id.String()), nil
		}
		return MarshalResult(vars)
	}
}

func variablesHistoryHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		window, err := apimap.ParseWindowArgs(request.GetArguments())
		if err != nil {
			return ToolError(err), nil
		}
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		snaps, err := srv.deps.Engine.GetVariableHistory(ctx, id)
		if err != nil {
			return instanceReadError("get variable history", err, "instance not found: "+id.String()), nil
		}
		return MarshalResult(apimap.VariableSnapshots(apimap.WindowVariableSnapshots(snaps, window)))
	}
}

func traceInterventionsHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		window, err := apimap.ParseWindowArgs(request.GetArguments())
		if err != nil {
			return ToolError(err), nil
		}
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		// Scoped read: a caller who may not see the run gets ErrNotFound
		// (existence not leaked), mapped to NOT_FOUND exactly as REST does.
		ivs, err := srv.deps.Engine.GetInterventions(ctx, id)
		if err != nil {
			return instanceReadError("get interventions", err, "instance not found: "+id.String()), nil
		}
		return MarshalResult(apimap.Interventions(apimap.WindowInterventions(ivs, window)))
	}
}
