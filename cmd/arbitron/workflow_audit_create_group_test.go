package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/domain/audit"
)

// G-19 (owner decision 2026-12-09): workflow create, group upsert and group
// delete each record exactly one audit event through every transport, and a
// refused operation records none.
func TestWorkflowCreateAndGroupOpsAuditedOnEveryTransport(t *testing.T) {
	for _, transport := range []string{"REST", "MCP", "arb"} {
		t.Run(transport, func(t *testing.T) {
			srv := startArbServer(t)
			ds := srv.DS
			ctx := adminCtxForLocalUser(t, ds)
			router := apiRouterLocal(t, ds)
			mcp := newMCPServer(ds)
			type event struct{ action, target, detail string }
			events := func() []event {
				rows, err := ds.db.QueryContext(ctx, "SELECT action, target, detail FROM audit_events ORDER BY occurred_at, rowid")
				require.NoError(t, err)
				defer rows.Close()
				var out []event
				for rows.Next() {
					var e event
					require.NoError(t, rows.Scan(&e.action, &e.target, &e.detail))
					out = append(out, e)
				}
				require.NoError(t, rows.Err())
				return out
			}
			// step runs one operation and asserts the audit events it added.
			step := func(label string, ok bool, run func() bool, want ...event) {
				t.Helper()
				before := len(events())
				require.Equal(t, ok, run(), "%s: success", label)
				after := events()
				require.Len(t, after, before+len(want), "%s: audit events added", label)
				for i, w := range want {
					got := after[before+i]
					assert.Equal(t, w.action, got.action, label)
					assert.Equal(t, w.target, got.target, label)
					if w.detail != "" {
						assert.JSONEq(t, w.detail, got.detail, label)
					}
				}
			}
			create := func() bool {
				switch transport {
				case "REST":
					return apiCall(t, router, http.MethodPost, "/api/v1/workflows", []byte(cliBranchesManifest)).Code == http.StatusCreated
				case "MCP":
					return !callMCPTool(t, mcp, ctx, "workflow_create", map[string]any{"manifest": cliBranchesManifest}).IsError
				}
				_, _, code := runArb(t, srv.URL, cliBranchesManifest, nil, "workflow", "create", "--file", "-")
				return code == arbcli.ExitOK
			}
			upsert := func(name string) func() bool {
				return func() bool {
					switch transport {
					case "REST":
						return apiCall(t, router, http.MethodPut, "/api/v1/workflows/"+name+"/groups/fanout", []byte(cliFanoutGroup)).Code == http.StatusOK
					case "MCP":
						return !callMCPTool(t, mcp, ctx, "workflow_group_upsert", map[string]any{"name": name, "group": cliFanoutGroup}).IsError
					}
					_, _, code := runArb(t, srv.URL, cliFanoutGroup, nil, "workflow", "group", "upsert", name, "fanout", "--file", "-")
					return code == arbcli.ExitOK
				}
			}
			del := func() bool {
				switch transport {
				case "REST":
					return apiCall(t, router, http.MethodDelete, "/api/v1/workflows/cli-branches/groups/fanout", nil).Code == http.StatusOK
				case "MCP":
					return !callMCPTool(t, mcp, ctx, "workflow_group_delete", map[string]any{"name": "cli-branches", "nodeId": "fanout"}).IsError
				}
				_, _, code := runArb(t, srv.URL, "", nil, "workflow", "group", "delete", "cli-branches", "fanout")
				return code == arbcli.ExitOK
			}

			step("create", true, create, event{audit.ActionWorkflowCreate, "cli-branches", `{"scope":"private"}`})
			step("duplicate create refused", false, create)
			step("upsert", true, upsert("cli-branches"), event{audit.ActionWorkflowGroupUpsert, "cli-branches", `{"nodeId":"fanout"}`})
			step("upsert into a missing workflow refused", false, upsert("no-such-workflow"))
			step("delete", true, del, event{audit.ActionWorkflowGroupDelete, "cli-branches", `{"nodeId":"fanout"}`})
			step("delete of a removed group refused", false, del)
		})
	}
}
