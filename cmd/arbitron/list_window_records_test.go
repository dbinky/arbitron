package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListWindow_InstanceListUsesExistingRepositoryWindow(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	ctx := adminCtxForLocalUser(t, ds)
	ids := []string{"00000000-0000-0000-0000-0000000000a1", "00000000-0000-0000-0000-0000000000a2", "00000000-0000-0000-0000-0000000000a3"}
	for i, id := range ids {
		run := &instance.Instance{ID: uuid.MustParse(id), OwnerID: localDefaultUser, WorkflowName: "instance-window", State: instance.StateCompleted, Priority: instance.PriorityNormal, WorkflowSnapshot: map[string]any{}, Variables: map[string]any{}, OriginalVariables: map[string]any{}, ModelPins: map[string]string{}, ModelPinsVersion: instance.ModelPinsVersionSnapshot}
		require.NoError(t, ds.instanceRepo.Create(ctx, run))
		_, err := ds.db.Exec(`UPDATE instances SET created_at = ? WHERE id = ?`, fmt.Sprintf("2020-01-02T03:04:0%dZ", i), id)
		require.NoError(t, err)
	}
	srv := newMCPServer(ds)
	for _, page := range []struct {
		query string
		args  map[string]any
		want  []string
	}{
		{"", nil, []string{ids[2], ids[1], ids[0]}},
		{"&limit=1&offset=1", map[string]any{"limit": 1, "offset": 1}, []string{ids[1]}},
		{"&offset=2", map[string]any{"offset": 2}, []string{ids[0]}},
		{"&offset=99", map[string]any{"offset": 99}, []string{}},
	} {
		ritems := getItems(t, apiRouterLocal(t, ds), "/api/v1/instances?workflowName=instance-window"+page.query, "")
		mitems := mcpItems(t, callMCPTool(t, srv, ctx, "instance_list", withArgs(map[string]any{"workflowName": "instance-window"}, page.args)), "")
		for _, items := range [][]json.RawMessage{ritems, mitems} {
			actual := make([]string, 0, len(items))
			for _, raw := range items {
				var v struct{ ID string }
				require.NoError(t, json.Unmarshal(raw, &v))
				actual = append(actual, v.ID)
			}
			assert.Equal(t, page.want, actual)
		}
	}
}

func TestRecordListWindows_TraceHistoryInterventions(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	ctx := context.Background()
	run := &instance.Instance{ModelPins: map[string]string{}, ModelPinsVersion: instance.ModelPinsVersionSnapshot, ID: uuid.New(), OwnerID: localDefaultUser, WorkflowName: "private-records", State: instance.StateCompleted, Priority: instance.PriorityNormal, WorkflowSnapshot: map[string]any{}, Variables: map[string]any{}, OriginalVariables: map[string]any{}}
	require.NoError(t, ds.instanceRepo.Create(ctx, run))
	ids := []uuid.UUID{uuid.MustParse("00000000-0000-0000-0000-0000000000e1"), uuid.MustParse("00000000-0000-0000-0000-0000000000e2"), uuid.MustParse("00000000-0000-0000-0000-0000000000e3")}
	at := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	ivRepo := adaptsqlite.NewInterventionRepo(ds.db)
	for i := 2; i >= 0; i-- {
		node := fmt.Sprintf("private-record-%d", i+1)
		require.NoError(t, ds.nodeExecRepo.Create(ctx, &instance.NodeExecution{ID: ids[i], InstanceID: run.ID, NodeID: node, Attempt: 1, Status: instance.NodeStatusSucceeded, Output: map[string]any{"secret": node}, StartedAt: at.Add(time.Duration(i) * time.Second)}))
		require.NoError(t, ds.snapshotRepo.Create(ctx, &instance.VariableSnapshot{ID: ids[i], InstanceID: run.ID, NodeID: node, Variables: map[string]any{"secret": node}}))
		_, err := ds.db.Exec(`UPDATE variable_snapshots SET captured_at = ? WHERE id = ?`, at.Add(time.Duration(i)*time.Second).Format(time.RFC3339), ids[i].String())
		require.NoError(t, err)
		require.NoError(t, ivRepo.Create(ctx, &instance.Intervention{ID: ids[i], InstanceID: run.ID, ActorUserID: localDefaultUser, Action: node, CreatedAt: at.Add(time.Duration(i) * time.Second)}))
		_, err = ds.db.Exec(`UPDATE instance_interventions SET created_at = ? WHERE id = ?`, at.Add(time.Duration(i)*time.Second).Format(time.RFC3339), ids[i].String())
		require.NoError(t, err)
	}
	owner := apiRegular(localDefaultUser)
	ownerCtx := identity.WithIdentity(ctx, owner)
	h := apiRouterAs(t, ds, owner)
	other := apiRouterAs(t, ds, apiRegular(groupOtherUser))
	otherCtx := identity.WithIdentity(ctx, apiRegular(groupOtherUser))
	srv := newMCPServer(ds)
	cases := []struct{ tool, path, table, column string }{
		{"trace_get", "trace", "node_executions", "started_at"},
		{"variables_history", "variables/history", "variable_snapshots", "captured_at"},
		{"trace_interventions", "interventions", "instance_interventions", "created_at"},
	}
	check := func(t *testing.T, items []json.RawMessage, want []int) {
		t.Helper()
		if !assert.Len(t, items, len(want)) {
			return
		}
		for j, i := range want {
			var v struct {
				ID, NodeID, Action string
				Variables, Output  map[string]any
			}
			require.NoError(t, json.Unmarshal(items[j], &v))
			assert.Equal(t, ids[i-1].String(), v.ID)
			name := fmt.Sprintf("private-record-%d", i)
			if v.Action != "" {
				assert.Equal(t, name, v.Action)
			} else {
				assert.Equal(t, name, v.NodeID)
				values := v.Output
				if values == nil {
					values = v.Variables
				}
				assert.Equal(t, name, values["secret"])
			}
		}
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			target := "/api/v1/instances/" + run.ID.String() + "/" + tc.path
			check(t, getItems(t, h, target, ""), []int{1, 2, 3})
			check(t, mcpItems(t, callMCPTool(t, srv, ownerCtx, tc.tool, map[string]any{"id": run.ID.String()}), ""), []int{1, 2, 3})
			for _, equal := range []bool{false, true} {
				if equal {
					_, err := ds.db.Exec("UPDATE "+tc.table+" SET "+tc.column+" = ? WHERE instance_id = ?", at.Format(time.RFC3339), run.ID.String())
					require.NoError(t, err)
				}
				for _, page := range []struct {
					query string
					args  map[string]any
					want  []int
				}{
					{"?limit=1&offset=1", map[string]any{"limit": 1, "offset": 1}, []int{2}},
					{"?offset=1", map[string]any{"offset": 1}, []int{2, 3}},
					{"?offset=99", map[string]any{"offset": 99}, []int{}},
				} {
					check(t, getItems(t, h, target+page.query, ""), page.want)
					check(t, mcpItems(t, callMCPTool(t, srv, ownerCtx, tc.tool, withArgs(map[string]any{"id": run.ID.String()}, page.args)), ""), page.want)
				}
			}
			for _, bad := range []struct {
				query   string
				args    map[string]any
				message string
			}{
				{"?limit=0", map[string]any{"limit": 0}, "invalid list window: limit must be an integer >= 1"},
				{"?offset=-1", map[string]any{"offset": -1}, "invalid list window: offset must be an integer >= 0"},
			} {
				rec := apiCall(t, h, http.MethodGet, target+bad.query, nil)
				require.Equal(t, 400, rec.Code)
				code, message := listWindowErr(t, rec.Body.Bytes())
				assert.Equal(t, "BAD_REQUEST", code)
				assert.Equal(t, bad.message, message)
				res := callMCPTool(t, srv, ownerCtx, tc.tool, withArgs(map[string]any{"id": run.ID.String()}, bad.args))
				require.True(t, res.IsError)
				env := decodeToolErrorText(t, mcpText(t, res))
				assert.Equal(t, "BAD_REQUEST", env.Code)
				assert.Equal(t, bad.message, env.Message)
			}
			for _, query := range []string{"", "?limit=1&offset=1", "?offset=99"} {
				rec := apiCall(t, other, http.MethodGet, target+query, nil)
				require.Equal(t, 404, rec.Code)
				assert.NotContains(t, rec.Body.String(), "private-record")
				args := map[string]any{"id": run.ID.String()}
				if query != "" {
					args["limit"] = 1
					args["offset"] = 1
				}
				res := callMCPTool(t, srv, otherCtx, tc.tool, args)
				require.True(t, res.IsError)
				assert.NotContains(t, mcpText(t, res), "private-record")
			}
			missing := uuid.New().String()
			rec := apiCall(t, h, http.MethodGet, strings.Replace(target, run.ID.String(), missing, 1)+"?limit=1", nil)
			require.Equal(t, 404, rec.Code)
			res := callMCPTool(t, srv, ownerCtx, tc.tool, map[string]any{"id": missing, "limit": 1})
			require.True(t, res.IsError)
		})
	}
}
