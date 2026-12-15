package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
)

// mcpRPCError is a JSON-RPC protocol error (not a tool error).
type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// callMCPToolRaw allows protocol-level refusals (unknown tools) to be asserted.
func callMCPToolRaw(t *testing.T, srv *adaptmcp.Server, ctx context.Context, tool string, args map[string]any) (*gomcp.CallToolResult, *mcpRPCError) {
	t.Helper()
	msg, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	require.NoError(t, err)
	raw, err := json.Marshal(srv.MCPServer().HandleMessage(ctx, json.RawMessage(msg)))
	require.NoError(t, err)
	var resp struct {
		Result *gomcp.CallToolResult `json:"result"`
		Error  *mcpRPCError          `json:"error"`
	}
	require.NoError(t, json.Unmarshal(raw, &resp), "%s", raw)
	return resp.Result, resp.Error
}

func TestRemovedToolsAbsentFromMCP(t *testing.T) {
	ds, _ := bootShapeStack(t)
	srv := newMCPServer(ds)
	listed := map[string]bool{}
	for _, tool := range srv.ListTools() {
		listed[tool.Name] = true
	}
	require.NotEmpty(t, listed)
	ctx := adminCtxForLocalUser(t, ds)
	raw, err := json.Marshal(srv.MCPServer().HandleMessage(ctx,
		json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)))
	require.NoError(t, err)
	var discovery struct {
		Result *gomcp.ListToolsResult `json:"result"`
		Error  *mcpRPCError           `json:"error"`
	}
	require.NoError(t, json.Unmarshal(raw, &discovery))
	require.Nil(t, discovery.Error)
	require.NotNil(t, discovery.Result)
	require.Len(t, discovery.Result.Tools, len(listed), "protocol discovery must match root registration")
	removed := apiparity.RemovedTools()
	require.Len(t, removed, 4, "exercise every frozen removed-tool identity")
	for _, name := range removed {
		t.Run(name, func(t *testing.T) {
			require.False(t, listed[name], "%s must not be advertised", name)
			for _, tool := range discovery.Result.Tools {
				require.NotEqual(t, name, tool.Name, "%s must not be advertised by tools/list", name)
			}
			res, rpcErr := callMCPToolRaw(t, srv, ctx, name,
				map[string]any{"instanceId": "00000000-0000-0000-0000-000000000001"})
			require.Nil(t, res, "%s must not produce a tool result", name)
			require.NotNil(t, rpcErr, "%s must fail at the protocol level", name)
			require.Equal(t, gomcp.INVALID_PARAMS, rpcErr.Code, "mcp-go's standard unknown-tool code")
			require.Contains(t, rpcErr.Message, fmt.Sprintf("tool '%s' not found", name))
		})
	}
}

func TestServerHasNoSubscriptionSurface(t *testing.T) {
	ds, _ := bootShapeStack(t)
	srv := newMCPServer(ds)
	_, has := reflect.TypeOf(srv).MethodByName("Subscriptions")
	require.False(t, has, "the MCP server must not expose a subscription manager")
	_, hasField := reflect.TypeOf(*srv).FieldByName("subs")
	require.False(t, hasField, "the MCP server must not hold a subscription manager")
}

// The production tools must pass without temporary rows, but adding an
// unmapped tool must still be rejected by the real route/table checker.
func TestParityTableRejectsToolWithoutRoute(t *testing.T) {
	ds, _ := bootShapeStack(t)
	routes := registeredRoutes(t, ds)
	require.Empty(t, checkParity(apiparity.Rows(), apiparity.RESTOnlyRoutes(), registeredTools(t, ds), routes),
		"production tools must all have parity rows and REST routes")

	readded := newMCPServer(ds)
	readded.AddTool(gomcp.NewTool("instance_subscribe", gomcp.WithDescription("re-added without a route")),
		func(context.Context, gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
			return gomcp.NewToolResultText("{}"), nil
		})
	var tools []string
	for _, tool := range readded.ListTools() {
		tools = append(tools, tool.Name)
	}
	sort.Strings(tools)
	require.Contains(t, checkParity(apiparity.Rows(), apiparity.RESTOnlyRoutes(), tools, routes),
		"tool instance_subscribe has no parity row")
}

// The removed-tool rules outlive the deleted rows: loaded workflow files naming
// each tool bare or harness-prefixed must still be reported by check-refs.
func TestCheckRefsStillDetectsRemovedTools(t *testing.T) {
	ds, _ := bootShapeStack(t)
	admin := adminCtxForLocalUser(t, ds)
	const name = "removed-tool-probe"
	require.NoError(t, ds.workflowSvc.Create(admin, name, layoutE2EWorkflow(name, "probe")))
	removed := apiparity.RemovedTools()
	require.Len(t, removed, 4, "seed every frozen removed-tool identity")
	var bare, prefixed strings.Builder
	for _, tool := range removed {
		fmt.Fprintf(&bare, "Call %s to follow the run.\n", tool)
		fmt.Fprintf(&prefixed, "Use mcp__arbitron__%s for updates.\n", tool)
	}
	require.NoError(t, ds.workflowSvc.WriteFile(admin, name, "prompt.md", []byte(bare.String())))
	require.NoError(t, ds.workflowSvc.WriteFile(admin, name, "notes.md", []byte(prefixed.String())))

	server := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	t.Cleanup(server.Close)
	stdout, stderr, code := runArb(t, server.URL, "", map[string]string{}, "workflow", "check-refs")
	require.Equal(t, 5, code, "findings exit 5; stderr: %s", stderr)

	type finding struct {
		Kind       string `json:"kind"`
		Workflow   string `json:"workflow"`
		Scope      string `json:"scope"`
		File       string `json:"file"`
		Line       int    `json:"line"`
		Tool       string `json:"tool"`
		Token      string `json:"token"`
		Confidence string `json:"confidence"`
	}
	files := map[string]map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(stdout))
	for sc.Scan() {
		var f finding
		require.NoError(t, json.Unmarshal(sc.Bytes(), &f), "finding is not JSON: %s", sc.Text())
		if f.Kind != "removed_tool" || f.Workflow != name {
			continue
		}
		require.Equal(t, "confirmed", f.Confidence, "%+v", f)
		require.Equal(t, "private", f.Scope, "%+v", f)
		require.Positive(t, f.Line, "%+v", f)
		require.Contains(t, f.Token, f.Tool, "%+v", f)
		if files[f.Tool] == nil {
			files[f.Tool] = map[string]bool{}
		}
		files[f.Tool][f.File] = true
	}
	require.NoError(t, sc.Err(), "truncated/failed NDJSON reads are not checker evidence")
	for _, tool := range removed {
		_, active := apiparity.Lookup(tool)
		require.False(t, active, "%s has no active row", tool)
		require.True(t, files[tool]["prompt.md"], "%s (bare) not detected; stdout: %s", tool, stdout)
		require.True(t, files[tool]["notes.md"], "%s (mcp__arbitron__ prefix) not detected; stdout: %s", tool, stdout)
	}
}
