package main

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/stretchr/testify/require"
)

func TestMCPDeps_WorkflowReadWired(t *testing.T) {
	ds := bootQueryStack(t)
	require.NotNil(t, ds.workflowRead)
	require.NotNil(t, ds.mcpDeps().WorkflowRead)
	require.Same(t, ds.httpDeps().WorkflowRead, ds.mcpDeps().WorkflowRead)
}

func TestMCPWorkflowReadMatchesCanonicalREST(t *testing.T) {
	t.Setenv("ARBITRON_LAYOUT_BROWSERPATH", filepath.Join(t.TempDir(), "missing-browser"))
	ds := bootQueryStack(t)
	ctx := adminCtxForLocalUser(t, ds)
	require.NoError(t, ds.workflowSvc.Create(ctx, "canonical", queryE2EWorkflow("canonical", "Authored graph")))
	revision := manifestRevisionOnDisk(t, ds, "canonical")
	waitTerminalWorkflowView(t, ds, ctx, "canonical", revision)
	compare := func() {
		t.Helper()
		rest := restValue(t, shapeRouter(ds), ctx, shapeREST{Method: http.MethodGet, Target: "/workflows/canonical?result=json"})
		mcp := mcpValue(t, newMCPServer(ds), ctx, "workflow_get", map[string]any{"name": "canonical"})
		requireSameJSON(t, rest, mcp)
		out := mcp.(map[string]any)
		require.Equal(t, revision, out["presentation"].(map[string]any)["revision"])
		arr := out["arrangement"].(map[string]any)
		require.Equal(t, revision, arr["savedRevision"])
		require.NotContains(t, arr, "geometry")
	}
	compare()
	out := mcpValue(t, newMCPServer(ds), ctx, "workflow_get", map[string]any{"name": "canonical"}).(map[string]any)
	require.Equal(t, true, out["arrangement"].(map[string]any)["available"])
	// Exercise the same real authorized manifest producer with a missing layout
	// query. Both adapters must consume the shared service's safe fallback.
	ds.workflowRead = layout.NewWorkflowReadService(ds.workflowSvc, nil)
	compare()
	out = mcpValue(t, newMCPServer(ds), ctx, "workflow_get", map[string]any{"name": "canonical"}).(map[string]any)
	require.Equal(t, "layout service not configured", out["arrangement"].(map[string]any)["availabilityError"])
	require.Equal(t, false, out["arrangement"].(map[string]any)["available"])
	require.Equal(t, "NOT_FOUND", mcpErr(t, newMCPServer(ds), shapeUserCtx(), "workflow_get", map[string]any{"name": "canonical"}).Code)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.Equal(t, "INTERNAL_ERROR", mcpErr(t, newMCPServer(ds), canceled, "workflow_get", map[string]any{"name": "canonical"}).Code)
	// A deliberately broken MCP root must not fall back to a repository read.
	deps := ds.mcpDeps()
	deps.WorkflowRead = nil
	srv := adaptmcp.NewServerWithDeps("test", "test", deps)
	adaptmcp.RegisterAllTools(srv)
	require.Equal(t, "UNAVAILABLE", mcpErr(t, srv, ctx, "workflow_get", map[string]any{"name": "canonical"}).Code)
}
