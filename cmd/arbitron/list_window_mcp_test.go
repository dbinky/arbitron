package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/schedule"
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
			ID: uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-0000000000f%d", i+1)), WorkflowName: "legacy-orphan", Type: notification.TypeScheduleSkipped, CreatedAt: at, UpdatedAt: at,
		}))
	}
	_, err := ds.db.Exec(`UPDATE notifications SET created_at = ? WHERE id IN (?, ?)`, base.Format(time.RFC3339), "00000000-0000-0000-0000-0000000000f1", "00000000-0000-0000-0000-0000000000f2")
	require.NoError(t, err)
	for i, detail := range []string{`{"n":"1"}`, `{"n":"2"}`} {
		ds.auditSvc.Record(admin, audit.ActionWorkflowPublish, "legacy-orphan", detail)
		_, err := ds.db.Exec(`UPDATE audit_events SET occurred_at = ? WHERE target = ? AND detail = ?`, base.Add(time.Duration(i)*time.Minute).Format(time.RFC3339), "legacy-orphan", detail)
		require.NoError(t, err)
	}
	for _, scope := range []struct {
		scope   workflow.Scope
		paths   []string
		content string
	}{
		{workflow.Private(localDefaultUser), []string{"a.md", "b.md", "c.md"}, "private shadow"},
		{workflow.Shared(), []string{"a.md", "c.md", "d.md"}, "shared original"},
	} {
		for _, path := range scope.paths {
			require.NoError(t, ds.workflowSvc.LibraryWrite(admin, scope.scope, path, []byte(scope.content+path)))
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
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			full := mcpItems(t, callMCPTool(t, srv, admin, tc.tool, withArgs(tc.args, map[string]any{"limit": 100})), tc.field)
			require.GreaterOrEqual(t, len(full), tc.min)
			var key string
			var want []string
			switch tc.tool {
			case "workflow_list":
				key, want = "name", []string{"group-child", "legacy-orphan"}
			case "workflow_list_files":
				want = []string{"a.md", "notes.md"}
			case "workflow_audit":
				key, want = "detail", []string{`{"n":"2"}`, `{"n":"1"}`}
			case "workflow_group_get":
				key, want = "nodeId", []string{"fan"}
			case "user_list":
				key, want = "username", []string{"local", "regular"}
			case "token_list":
				key, want = "label", []string{"window-b", "window-a"}
			case "schedule_list":
				key, want = "cronExpr", []string{"0 10 * * *", "0 9 * * *"}
			case "notification_list":
				key, want = "ID", []string{"00000000-0000-0000-0000-0000000000f1", "00000000-0000-0000-0000-0000000000f2"}
			case "connection_list":
				key, want = "name", []string{"window-conn-a", "window-conn-b"}
			case "profile_list":
				key, want = "alias", []string{"default-agent", "default-chat"}
			}
			values := make([]string, 0, len(full))
			for _, raw := range full {
				var value string
				if key == "" {
					require.NoError(t, json.Unmarshal(raw, &value))
				} else {
					var item map[string]json.RawMessage
					require.NoError(t, json.Unmarshal(raw, &item))
					if tc.tool == "workflow_audit" {
						var compact bytes.Buffer
						require.NoError(t, json.Compact(&compact, item[key]))
						value = compact.String()
					} else {
						require.NoError(t, json.Unmarshal(item[key], &value), "%s: %s", key, raw)
					}
				}
				values = append(values, value)
			}
			assert.Equal(t, want, values, "manual visible service order")

			got := mcpItems(t, callMCPTool(t, srv, admin, tc.tool, withArgs(tc.args, map[string]any{"limit": 1, "offset": 1})), tc.field)
			assert.Equal(t, windowOf(full, 1, 1), got)
			got = mcpItems(t, callMCPTool(t, srv, admin, tc.tool, withArgs(tc.args, map[string]any{"limit": 1})), tc.field)
			assert.Equal(t, windowOf(full, 0, 1), got)
			got = mcpItems(t, callMCPTool(t, srv, admin, tc.tool, withArgs(tc.args, map[string]any{"offset": 99})), tc.field)
			assert.Empty(t, got)

			for _, bad := range []map[string]any{{"limit": 0}, {"limit": "1"}, {"limit": 1.5}} {
				res := callMCPTool(t, srv, admin, tc.tool, withArgs(tc.args, bad))
				require.True(t, res.IsError, "%v", bad)
				if strings.HasPrefix(tc.tool, "workflow_") {
					requireMCPCodedError(t, res, "BAD_REQUEST", "invalid list window: limit must be an integer >= 1", "%v", bad)
				} else {
					assert.Equal(t, "invalid list window: limit must be an integer >= 1", mcpText(t, res), "%v", bad)
				}
			}
			res := callMCPTool(t, srv, admin, tc.tool, withArgs(tc.args, map[string]any{"offset": -1}))
			require.True(t, res.IsError)
			if strings.HasPrefix(tc.tool, "workflow_") {
				requireMCPCodedError(t, res, "BAD_REQUEST", "invalid list window: offset must be an integer >= 0")
			} else {
				assert.Equal(t, "invalid list window: offset must be an integer >= 0", mcpText(t, res))
			}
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
	assert.Equal(t, indent(apimap.AuditEvents(events)), mcpText(t, callMCPTool(t, srv, admin, "workflow_audit", map[string]any{"name": "legacy-orphan"})), "preserve every event value under the canonical projection")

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
		"trace_get", "variables_history", "trace_interventions",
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
	for _, page := range []struct {
		args            map[string]any
		private, shared []string
	}{
		{nil, []string{"a.md", "b.md", "c.md"}, []string{"a.md", "c.md", "d.md"}},
		{map[string]any{"limit": 1, "offset": 1}, []string{"b.md"}, []string{"c.md"}},
		{map[string]any{"offset": 2}, []string{"c.md"}, []string{"d.md"}},
		{map[string]any{"offset": 99}, []string{}, []string{}},
	} {
		res = callMCPTool(t, srv, admin, "workflow_list_files", withArgs(map[string]any{"name": "@lib"}, page.args))
		require.False(t, res.IsError, mcpText(t, res))
		require.NoError(t, json.Unmarshal([]byte(mcpText(t, res)), &listing))
		assert.Equal(t, page.private, listing.Private)
		assert.Equal(t, page.shared, listing.Shared)
	}
	for _, bad := range []map[string]any{{"limit": 0}, {"offset": -1}} {
		res = callMCPTool(t, srv, admin, "workflow_list_files", withArgs(map[string]any{"name": "@lib"}, bad))
		require.True(t, res.IsError)
		assert.Contains(t, mcpText(t, res), "invalid list window:")
	}

	res = callMCPTool(t, srv, admin, "workflow_group_get", map[string]any{"name": "legacy-orphan", "nodeId": "fan", "offset": 1})
	require.True(t, res.IsError)
	requireMCPCodedError(t, res, "BAD_REQUEST", "limit and offset apply only when nodeId is omitted")
	for _, args := range []map[string]any{{"limit": 1}, {"offset": 0}} {
		res = callMCPTool(t, srv, admin, "workflow_group_get", withArgs(map[string]any{"name": "legacy-orphan", "nodeId": "fan"}, args))
		require.True(t, res.IsError)
		requireMCPCodedError(t, res, "BAD_REQUEST", "limit and offset apply only when nodeId is omitted")
	}
	res = callMCPTool(t, srv, admin, "workflow_group_get", map[string]any{"name": "legacy-orphan", "nodeId": "fan", "limit": nil, "offset": nil})
	assert.False(t, res.IsError, mcpText(t, res))
}

func TestListWindowMCP_AdminOnlyListsStillRefuseRegularUsers(t *testing.T) {
	ds, _ := bootListWindowStack(t)
	srv := newMCPServer(ds)
	regular := identity.WithIdentity(context.Background(), apiRegular(apiRegularUser))

	res := callMCPTool(t, srv, regular, "connection_list", map[string]any{"limit": 1})
	require.True(t, res.IsError)
	assert.Equal(t, adaptmcp.ToolErrorDetail{Code: "FORBIDDEN", Message: "forbidden: admin only"}, decodeToolErrorText(t, mcpText(t, res)))
	_, err := ds.connSvc.List(regular)
	assert.ErrorIs(t, err, identity.ErrForbidden)

	res = callMCPTool(t, srv, regular, "user_list", map[string]any{"limit": 1})
	require.True(t, res.IsError, mcpText(t, res))
	_, err = ds.userSvc.List(regular)
	assert.ErrorIs(t, err, identity.ErrForbidden)

	res = callMCPTool(t, srv, regular, "workflow_audit", map[string]any{"name": "legacy-orphan", "limit": 1})
	require.True(t, res.IsError)
	requireMCPCodedError(t, res, "FORBIDDEN", "not authorized: workflow audit trail is admin-only")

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

func TestListWindow_EqualTimestampPagesAcrossTransports(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	admin := adminCtxForLocalUser(t, ds)
	at := "2020-01-02T03:04:05Z"
	ids := []string{"00000000-0000-0000-0000-0000000000d1", "00000000-0000-0000-0000-0000000000d2", "00000000-0000-0000-0000-0000000000d3"}
	for i := 2; i >= 0; i-- {
		id := uuid.MustParse(ids[i])
		require.NoError(t, ds.userRepo.Create(context.Background(), &instance.User{ID: id, Username: ids[i], Role: identity.RoleUser}))
		_, tok, err := ds.tokenSvc.Mint(admin, ids[i])
		require.NoError(t, err)
		_, err = ds.db.Exec(`UPDATE api_tokens SET id = ?, created_at = ? WHERE id = ?`, ids[i], at, tok.ID.String())
		require.NoError(t, err)
		s, err := ds.scheduleSvc.Create(admin, schedule.CreateInput{WorkflowName: "legacy-orphan", CronExpr: "0 9 * * *", Timezone: "UTC"})
		require.NoError(t, err)
		_, err = ds.db.Exec(`UPDATE schedules SET id = ?, created_at = ? WHERE id = ?`, ids[i], at, s.ID.String())
		require.NoError(t, err)
		require.NoError(t, ds.notifRepo.Create(context.Background(), &notification.Notification{ID: id, Type: notification.TypeScheduleSkipped, CreatedAt: time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC), UpdatedAt: time.Now()}))
		_, err = ds.db.Exec(`UPDATE notifications SET created_at = ? WHERE id = ?`, at, ids[i])
		require.NoError(t, err)
	}
	_, err := ds.db.Exec(`UPDATE users SET created_at = ?`, at)
	require.NoError(t, err)
	srv := newMCPServer(ds)
	h := apiRouterLocal(t, ds)
	for _, tc := range []struct {
		tool, path, field string
		want              []string
	}{
		{"user_list", "/api/v1/users", "", []string{localDefaultUser.String(), ids[0], ids[1], ids[2]}},
		{"token_list", "/api/v1/tokens", "", ids},
		{"schedule_list", "/api/v1/schedules", "schedules", ids},
		{"notification_list", "/api/v1/notifications", "items", ids},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			for offset := 0; offset < 2; offset++ {
				res := apiCall(t, h, http.MethodGet, tc.path+"?limit=1&offset="+fmt.Sprint(offset), nil)
				require.Equal(t, 200, res.Code, res.Body.String())
				ritems := jsonItems(t, res.Body.Bytes(), tc.field)
				field := tc.field
				if tc.tool == "notification_list" {
					field = ""
				}
				mitems := mcpItems(t, callMCPTool(t, srv, admin, tc.tool, map[string]any{"limit": 1, "offset": offset}), field)
				for _, items := range [][]json.RawMessage{ritems, mitems} {
					require.Len(t, items, 1)
					var v struct{ ID string }
					require.NoError(t, json.Unmarshal(items[0], &v))
					assert.Equal(t, tc.want[offset], v.ID)
				}
				if tc.tool == "notification_list" {
					var page struct {
						HasMore bool `json:"hasMore"`
					}
					require.NoError(t, json.Unmarshal(res.Body.Bytes(), &page))
					assert.True(t, page.HasMore)
				}
			}
		})
	}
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

	// Populate beyond the cap so ignoring limit cannot pass vacuously.
	for i := 0; i < 105; i++ {
		require.NoError(t, ds.notifRepo.Create(context.Background(), &notification.Notification{ID: uuid.New(), Type: notification.TypeScheduleSkipped}))
	}
	defaults := mcpItems(t, callMCPTool(t, newMCPServer(ds), admin, "notification_list", nil), "")
	assert.Len(t, defaults, 20, "omitting limit retains the default page")
	// An explicit MCP limit above 100 is capped like REST's.
	items = mcpItems(t, callMCPTool(t, newMCPServer(ds), admin, "notification_list", map[string]any{"limit": 500}), "")
	assert.Len(t, items, 100)
	rec = apiCall(t, apiRouterLocal(t, ds), http.MethodGet, "/api/v1/notifications?limit=500", nil)
	require.Equal(t, 200, rec.Code)
	assert.Len(t, jsonItems(t, rec.Body.Bytes(), "items"), 100)
}

// The converted provider lists retain their windows and return coded errors.
func TestListWindowMCP_ProviderListsUseCodedWindowErrors(t *testing.T) {
	ds, admin := bootListWindowStack(t)
	srv := newMCPServer(ds)
	limitErr := adaptmcp.ToolErrorDetail{Code: "BAD_REQUEST", Message: "invalid list window: limit must be an integer >= 1"}
	offsetErr := adaptmcp.ToolErrorDetail{Code: "BAD_REQUEST", Message: "invalid list window: offset must be an integer >= 0"}
	coded := func(t *testing.T, tool string, args map[string]any) adaptmcp.ToolErrorDetail {
		t.Helper()
		res := callMCPTool(t, srv, admin, tool, args)
		require.True(t, res.IsError, "%s %v", tool, args)
		return decodeToolErrorText(t, mcpText(t, res))
	}
	for _, tool := range []string{"connection_list", "profile_list"} {
		t.Run(tool, func(t *testing.T) {
			full := mcpItems(t, callMCPTool(t, srv, admin, tool, nil), "")
			require.GreaterOrEqual(t, len(full), 2)
			got := mcpItems(t, callMCPTool(t, srv, admin, tool, map[string]any{"limit": 1, "offset": 1}), "")
			assert.Equal(t, windowOf(full, 1, 1), got)
			got = mcpItems(t, callMCPTool(t, srv, admin, tool, map[string]any{"limit": 1}), "")
			assert.Equal(t, windowOf(full, 0, 1), got)
			got = mcpItems(t, callMCPTool(t, srv, admin, tool, map[string]any{"offset": 99}), "")
			assert.Empty(t, got)
			for _, bad := range []map[string]any{{"limit": 0}, {"limit": "1"}, {"limit": 1.5}} {
				assert.Equal(t, limitErr, coded(t, tool, bad), "%v", bad)
			}
			assert.Equal(t, offsetErr, coded(t, tool, map[string]any{"offset": -1}))
		})
	}
	assert.Equal(t, offsetErr, coded(t, "connection_models", map[string]any{"name": "ghost-conn", "offset": -1}))
	assert.Equal(t, limitErr, coded(t, "model_catalog_list", map[string]any{"limit": 0}))
}
