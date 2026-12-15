package mcp

// RegisterAllTools registers all MCP tools (workflow, instance, trace, system,
// interactive, connection, profile, token, user, layout retry and schedule)
// with the given server.
func RegisterAllTools(srv *Server) {
	RegisterWorkflowTools(srv)
	RegisterInstanceTools(srv)
	RegisterTraceTools(srv)
	RegisterSystemTools(srv)
	RegisterModelIdentityPolicyTools(srv)
	RegisterModelCatalogTools(srv)
	RegisterInteractiveTools(srv)
	RegisterConnectionTools(srv)
	RegisterProfileTools(srv)
	RegisterTokenTools(srv)
	RegisterRunnerKeyTools(srv)
	RegisterUserTools(srv)
	RegisterLayoutTools(srv)
	RegisterScheduleTools(srv)
	RegisterRunnerTools(srv)
}
