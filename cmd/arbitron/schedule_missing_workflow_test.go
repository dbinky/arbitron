package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/arbcli"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/workflow"
)

// A schedule may outlive its workflow, or be created before that workflow
// exists. Catch a swallowed Runner.Fire trigger error at every client boundary,
// and verify refusal does not create an instance or move the cron position.
func TestScheduleMissingWorkflowRefusesRunNow(t *testing.T) {
	for _, transport := range []string{"REST", "MCP", "arb"} {
		for _, deleted := range []bool{false, true} {
			name := "never existed"
			if deleted {
				name = "deleted after create"
			}
			t.Run(transport+"/"+name, func(t *testing.T) {
				srv := startArbServer(t)
				ds := srv.DS
				ctx := adminCtxForLocalUser(t, ds)
				router, mcp := shapeRouter(ds), newMCPServer(ds)
				const workflowName = "schedule-missing-workflow"
				const cron = "0 3 1 1 *"
				if deleted {
					admSeedWorkflow(t, ds, workflowName)
				}
				// Disabled schedules still allow manual runs; a missing workflow
				// must fail at the trigger boundary in that case too.
				enabled := !deleted
				var raw []byte
				switch transport {
				case "REST":
					status, body := restDo(t, router, ctx, shapeREST{Method: http.MethodPost, Target: "/schedules", Body: map[string]any{
						"workflowName": workflowName, "cronExpr": cron, "enabled": enabled,
					}})
					require.Equal(t, http.StatusCreated, status, string(body))
					raw = body
				case "MCP":
					value := mcpValue(t, mcp, ctx, "schedule_create", map[string]any{
						"workflowName": workflowName, "cronExpr": cron, "enabled": enabled,
					})
					var err error
					raw, err = json.Marshal(value)
					require.NoError(t, err)
				case "arb":
					args := []string{"schedule", "create", workflowName, "--cron-expr", cron}
					if !enabled {
						args = append(args, "--enabled=false")
					}
					stdout, stderr, code := runArb(t, srv.URL, "", nil, args...)
					require.Equal(t, arbcli.ExitOK, code, stderr)
					requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
					raw = []byte(stdout)
				}
				var created apidto.Schedule
				require.NoError(t, json.Unmarshal(raw, &created))
				id, err := uuid.Parse(created.ID)
				require.NoError(t, err)
				require.NotEqual(t, uuid.Nil, id)
				require.Equal(t, workflowName, created.WorkflowName)
				require.Equal(t, localDefaultUser.String(), created.CreatorID)
				require.Equal(t, enabled, created.Enabled)
				require.Nil(t, created.LastFiredAt)
				if deleted {
					require.NotEqual(t, uuid.Nil.String(), created.WorkflowID)
					status, body := restDo(t, router, ctx, shapeREST{Method: http.MethodDelete, Target: "/workflows/" + workflowName})
					require.True(t, status >= 200 && status < 300, "delete: %d %s", status, body)
				} else {
					// Keep create's best-effort name binding, rather than inventing
					// a rejection policy for workflows not yet present.
					require.Equal(t, uuid.Nil.String(), created.WorkflowID)
				}
				_, err = ds.workflowSvc.Load(ctx, workflowName)
				require.ErrorIs(t, err, workflow.ErrNotFound)
				repo := adaptsqlite.NewScheduleRepo(ds.db)
				if deleted {
					lastFired := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
					require.NoError(t, repo.SetLastFired(ctx, id, lastFired))
				}
				before, err := repo.Get(ctx, id)
				require.NoError(t, err)
				require.Equal(t, workflowName, before.WorkflowName)
				require.Equal(t, localDefaultUser, before.CreatorID)
				require.Equal(t, enabled, before.Enabled)
				if deleted {
					require.NotNil(t, before.LastFiredAt)
					require.True(t, before.LastFiredAt.Equal(time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)))
				} else {
					require.Nil(t, before.LastFiredAt)
				}
				var instanceCount int
				require.NoError(t, ds.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM instances").Scan(&instanceCount))

				for _, force := range []bool{false, true} {
					switch transport {
					case "REST":
						status, body := restDo(t, router, ctx, shapeREST{Method: http.MethodPost, Target: "/schedules/" + id.String() + "/run", Body: map[string]any{"force": force}})
						require.Equal(t, http.StatusInternalServerError, status, string(body))
						require.JSONEq(t, `{"code":"INTERNAL_ERROR","error":"internal server error"}`, string(body))
					case "MCP":
						detail := mcpErr(t, mcp, ctx, "schedule_run_now", map[string]any{"id": id.String(), "force": force})
						require.Equal(t, "INTERNAL_ERROR", detail.Code)
						require.Equal(t, "internal server error", detail.Message)
					case "arb":
						args := []string{"schedule", "run-now", id.String()}
						if force {
							args = append(args, "--force")
						}
						stdout, stderr, code := runArb(t, srv.URL, "", nil, args...)
						require.Equal(t, arbcli.ExitUnavailable, code, stderr)
						require.Empty(t, stdout)
						require.Equal(t, arbErrorEnvelope{Code: "INTERNAL_ERROR", Message: "internal server error (server " + srv.URL + ")", Status: 500}, decodeArbError(t, stderr))
						requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
					}
					after, err := repo.Get(ctx, id)
					require.NoError(t, err)
					require.Equal(t, before, after, "refused manual run must preserve the schedule, including LastFiredAt")
					var afterCount int
					require.NoError(t, ds.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM instances").Scan(&afterCount))
					require.Equal(t, instanceCount, afterCount, "refused manual run must not persist even a failed instance")
				}
			})
		}
	}
}
