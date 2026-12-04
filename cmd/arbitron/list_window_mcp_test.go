package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
)

// bootListWindowStack boots the real stack with the master key set (so
// connections can be sealed) and seeds two items for every windowed MCP list.
func bootListWindowStack(t *testing.T) (*domainStack, context.Context) {
	t.Helper()
	t.Setenv("ARBITRON_MASTER_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x5d}, 32)))
	ds, ws := bootGroupAuthoringStack(t)
	admin := seedListWindowFixtures(t, ds, ws)
	for _, name := range []string{"window-conn-a", "window-conn-b"} {
		require.NoError(t, ds.connSvc.Create(admin, provider.Connection{Name: name, Provider: "openrouter", BaseURL: "https://example.invalid/v1"}, "sk-test-SYNTHETIC-0001"))
	}
	base := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		at := base.Add(time.Duration(i) * time.Minute)
		require.NoError(t, ds.notifRepo.Create(context.Background(), &notification.Notification{
			ID: uuid.New(), WorkflowName: "legacy-orphan", Type: notification.TypeScheduleSkipped, CreatedAt: at, UpdatedAt: at,
		}))
	}
	for _, detail := range []string{`{"n":"1"}`, `{"n":"2"}`} {
		ds.auditSvc.Record(admin, audit.ActionWorkflowPublish, "legacy-orphan", detail)
	}
	for _, scope := range []workflow.Scope{workflow.Private(localDefaultUser), workflow.Shared()} {
		for _, path := range []string{"a.md", "b.md", "c.md"} {
			require.NoError(t, ds.workflowSvc.LibraryWrite(admin, scope, path, []byte("synthetic "+path)))
		}
	}
	return ds, admin
}

func withArgs(base, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func mcpItems(t *testing.T, res *gomcp.CallToolResult, field string) []json.RawMessage {
	t.Helper()
	text := mcpText(t, res)
	require.False(t, res.IsError, text)
	return jsonItems(t, []byte(text), field)
}

func TestListWindowMCP_EveryWindowedToolSlicesItsServiceList(t *testing.T) {
	ds, admin := bootListWindowStack(t)
	srv := newMCPServer(ds)
	cases := []struct {
		tool  string
		args  map[string]any
		field string
		min   int
	}{
		{"workflow_list", nil, "", 2},
		{"workflow_list_files", map[string]any{"name": "legacy-orphan"}, "", 2},
		{"workflow_audit", map[string]any{"name": "legacy-orphan"}, "", 2},
		{"workflow_group_get", map[string]any{"name": "legacy-orphan"}, "", 1},
		{"user_list", nil, "", 2},
		{"token_list", nil, "", 2},
		{"schedule_list", nil, "schedules", 2},
		{"notification_list", nil, "", 2},
		{"connection_list", nil, "", 2},
		{"profile_list", nil, "", 2},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			full := mcpItems(t, callMCPTool(t, srv, admin, tc.tool, tc.args), tc.field)
			require.GreaterOrEqual(t, len(full), tc.min)

			got := mcpItems(t, callMCPTool(t, srv, admin, tc.tool, withArgs(tc.args, map[string]any{"limit": 1, "offset": 1})), tc.field)
			assert.Equal(t, windowOf(full, 1, 1), got)
			got = mcpItems(t, callMCPTool(t, srv, admin, tc.tool, withArgs(tc.args, map[string]any{"limit": 1})), tc.field)
			assert.Equal(t, windowOf(full, 0, 1), got)
			got = mcpItems(t, callMCPTool(t, srv, admin, tc.tool, withArgs(tc.args, map[string]any{"offset": 99})), tc.field)
			assert.Empty(t, got)

			for _, bad := range []map[string]any{{"limit": 0}, {"limit": "1"}, {"limit": 1.5}} {
				res := callMCPTool(t, srv, admin, tc.tool, withArgs(tc.args, bad))
				require.True(t, res.IsError, "%v", bad)
				assert.Equal(t, "invalid list window: limit must be an integer >= 1", mcpText(t, res), "%v", bad)
			}
			res := callMCPTool(t, srv, admin, tc.tool, withArgs(tc.args, map[string]any{"offset": -1}))
			require.True(t, res.IsError)
			assert.Equal(t, "invalid list window: offset must be an integer >= 0", mcpText(t, res))
		})
	}
}

// Old no-argument requests must produce byte-identical text: the service
// result marshalled exactly as MarshalResult does (two-space indent).
func TestListWindowMCP_NoArgumentOutputIsUnchanged(t *testing.T) {
	ds, admin := bootListWindowStack(t)
	srv := newMCPServer(ds)
	indent := func(v any) string {
		b, err := json.MarshalIndent(v, "", "  ")
		require.NoError(t, err)
		return string(b)
	}

	summaries, err := ds.workflowSvc.List(admin)
	require.NoError(t, err)
	assert.Equal(t, indent(summaries), mcpText(t, callMCPTool(t, srv, admin, "workflow_list", nil)))

	groups, err := ds.workflowSvc.ListGroups(admin, "legacy-orphan")
	require.NoError(t, err)
	assert.Equal(t, indent(groups), mcpText(t, callMCPTool(t, srv, admin, "workflow_group_get", map[string]any{"name": "legacy-orphan"})))

	notifs, err := ds.notifRepo.List(admin, notification.ListFilters{})
	require.NoError(t, err)
	assert.Equal(t, indent(notifs), mcpText(t, callMCPTool(t, srv, admin, "notification_list", nil)))

	events, err := ds.auditSvc.ListByTarget(admin, "legacy-orphan")
	require.NoError(t, err)
	assert.Equal(t, indent(events), mcpText(t, callMCPTool(t, srv, admin, "workflow_audit", map[string]any{"name": "legacy-orphan"})))

	files, err := ds.workflowSvc.ListFiles(admin, "legacy-orphan")
	require.NoError(t, err)
	assert.Equal(t, indent(files), mcpText(t, callMCPTool(t, srv, admin, "workflow_list_files", map[string]any{"name": "legacy-orphan"})))
}

func TestListWindowMCP_SchemasDeclareOptionalLimitAndOffset(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	srv := newMCPServer(ds)
	tools := map[string]gomcp.Tool{}
	for _, tool := range srv.ListTools() {
		tools[tool.Name] = tool
	}
	for _, name := range []string{
		"workflow_list", "workflow_list_files", "user_list", "token_list", "schedule_list", "notification_list",
		"connection_list", "profile_list", "model_catalog_list", "workflow_audit", "connection_models", "workflow_group_get",
	} {
		tool, ok := tools[name]
		require.True(t, ok, name)
		for _, arg := range []string{"limit", "offset"} {
			prop, ok := tool.InputSchema.Properties[arg].(map[string]any)
			require.True(t, ok, "%s must declare %s", name, arg)
			assert.Equal(t, "number", prop["type"], "%s.%s", name, arg)
			assert.NotContains(t, tool.InputSchema.Required, arg, "%s.%s is optional", name, arg)
		}
	}
	// Refresh takes no arguments.
	for _, name := range []string{"model_catalog_refresh"} {
		tool, ok := tools[name]
		require.True(t, ok, name)
		assert.NotContains(t, tool.InputSchema.Properties, "limit", name)
		assert.NotContains(t, tool.InputSchema.Properties, "offset", name)
	}
}

func TestListWindowMCP_LibWindowAndNodeIDGuard(t *testing.T) {
	ds, admin := bootListWindowStack(t)
	srv := newMCPServer(ds)

	res := callMCPTool(t, srv, admin, "workflow_list_files", map[string]any{"name": "@lib", "limit": 1})
	require.False(t, res.IsError, mcpText(t, res))
	var listing struct{ Private, Shared []string }
	require.NoError(t, json.Unmarshal([]byte(mcpText(t, res)), &listing))
	assert.Equal(t, []string{"a.md"}, listing.Private)
	assert.Equal(t, []string{"a.md"}, listing.Shared)
	res = callMCPTool(t, srv, admin, "workflow_list_files", map[string]any{"name": "@lib"})
	assert.False(t, res.IsError, "the @lib listing without a window is unchanged: %s", mcpText(t, res))

	res = callMCPTool(t, srv, admin, "workflow_group_get", map[string]any{"name": "legacy-orphan", "nodeId": "fan", "offset": 1})
	require.True(t, res.IsError)
	assert.Equal(t, "limit and offset apply only when nodeId is omitted", mcpText(t, res))
	res = callMCPTool(t, srv, admin, "workflow_group_get", map[string]any{"name": "legacy-orphan", "nodeId": "fan"})
	assert.False(t, res.IsError, mcpText(t, res))
}

func TestListWindowMCP_AdminOnlyListsStillRefuseRegularUsers(t *testing.T) {
	ds, _ := bootListWindowStack(t)
	srv := newMCPServer(ds)
	regular := identity.WithIdentity(context.Background(), apiRegular(apiRegularUser))

	res := callMCPTool(t, srv, regular, "connection_list", map[string]any{"limit": 1})
	require.True(t, res.IsError)
	assert.Equal(t, "forbidden: admin only", mcpText(t, res))
	_, err := ds.connSvc.List(regular)
	assert.ErrorIs(t, err, identity.ErrForbidden)

	res = callMCPTool(t, srv, regular, "user_list", map[string]any{"limit": 1})
	require.True(t, res.IsError, mcpText(t, res))
	_, err = ds.userSvc.List(regular)
	assert.ErrorIs(t, err, identity.ErrForbidden)

	res = callMCPTool(t, srv, regular, "workflow_audit", map[string]any{"name": "legacy-orphan", "limit": 1})
	require.True(t, res.IsError)
	assert.Equal(t, "not authorized: workflow audit trail is admin-only", mcpText(t, res))

	// Regular users succeed where MCP allows them, windowed after visibility.
	other := identity.WithIdentity(context.Background(), apiRegular(groupOtherUser))
	names := itemNames(t, mcpItems(t, callMCPTool(t, srv, other, "workflow_list", map[string]any{"limit": 100}), ""))
	assert.Contains(t, names, "hidden-child")
	assert.NotContains(t, names, "group-child")
}

func TestListWindow_RESTAndMCPAgreeOnWorkflowWindow(t *testing.T) {
	ds, admin := bootListWindowStack(t)
	restNames := itemNames(t, getItems(t, apiRouterLocal(t, ds), "/api/v1/workflows?limit=1&offset=1", ""))
	mcpNames := itemNames(t, mcpItems(t, callMCPTool(t, newMCPServer(ds), admin, "workflow_list", map[string]any{"limit": 1, "offset": 1}), ""))
	require.Len(t, restNames, 1)
	assert.Equal(t, restNames, mcpNames)
}

// Phase 2 aligns explicit windows; phase 5 adopts the canonical REST envelope.
func TestListWindowMCP_NotificationExplicitWindowMatchesREST(t *testing.T) {
	ds, admin := bootListWindowStack(t)

	rec := apiCall(t, apiRouterLocal(t, ds), http.MethodGet, "/api/v1/notifications?limit=1&offset=1", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))

	items := mcpItems(t, callMCPTool(t, newMCPServer(ds), admin, "notification_list", map[string]any{"limit": 1, "offset": 1}), "")
	require.Len(t, items, 1)
	var n struct{ ID string }
	require.NoError(t, json.Unmarshal(items[0], &n))
	require.Len(t, page.Items, 1)
	assert.Equal(t, page.Items[0].ID, n.ID)

	// An explicit MCP limit above 100 is capped like REST's.
	items = mcpItems(t, callMCPTool(t, newMCPServer(ds), admin, "notification_list", map[string]any{"limit": 500}), "")
	assert.LessOrEqual(t, len(items), 100)
}
