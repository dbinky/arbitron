package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/instance"
)

const cliRunManifest = `{"name":"cli-run","description":"run through arb","author":"e2e",
 "inputs":[{"name":"topic","type":"string","description":"what to do","required":true},
           {"name":"count","type":"number","description":"how many","required":false}],
 "nodes":[{"id":"start","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"done","operation":"set","value":true}]}}],
 "edges":[]}`

// triggerCLIRun creates cli-run once per server and triggers it through arb.
func triggerCLIRun(t *testing.T, srv *arbServer, args ...string) uuid.UUID {
	t.Helper()
	if _, err := srv.DS.workflowSvc.Load(adminCtxForLocalUser(t, srv.DS), "cli-run"); err != nil {
		_, stderr, code := runArb(t, srv.URL, cliRunManifest, nil, "workflow", "create", "--file", "-")
		require.Equal(t, arbcli.ExitOK, code, stderr)
	}
	full := append([]string{"instance", "trigger", "cli-run", "--quiet"}, args...)
	stdout, stderr, code := runArb(t, srv.URL, "", nil, full...)
	require.Equal(t, arbcli.ExitOK, code, stderr)
	id, err := uuid.Parse(strings.TrimSuffix(stdout, "\n"))
	require.NoError(t, err, "--quiet must print only the instance id, got %q", stdout)
	return id
}

func waitArbInstanceState(t *testing.T, ds *domainStack, id uuid.UUID, want instance.State) *instance.Instance {
	t.Helper()
	var got *instance.Instance
	require.Eventually(t, func() bool {
		inst, err := ds.instanceRepo.Get(context.Background(), id)
		if err != nil || inst == nil {
			return false
		}
		got = inst
		return inst.State == want
	}, 20*time.Second, 50*time.Millisecond, "instance %s never reached %s", id, want)
	return got
}

func TestArbInstanceTriggerQuietPrintsOnlyIDAndStoresTypedInputs(t *testing.T) {
	srv := startArbServer(t)
	id := triggerCLIRun(t, srv, "--input", "topic=hello", "--inputs-json", `{"count":3,"topic":"ignored"}`, "--priority", "high")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "instance_trigger", map[string]string{"name": "cli-run"})
	require.Equal(t, map[string]any{
		"variables": map[string]any{"topic": "hello", "count": float64(3)},
		"priority":  "high",
	}, arbBodyJSON(t, ex))
	var receipt struct {
		InstanceID string `json:"instanceId"`
	}
	require.NoError(t, json.Unmarshal(ex.RespBody, &receipt))
	require.Equal(t, receipt.InstanceID, id.String())
	inst := waitArbInstanceState(t, srv.DS, id, instance.StateCompleted)
	require.Equal(t, "cli-run", inst.WorkflowName)
	require.Equal(t, "hello", inst.Variables["topic"], "--input wins over --inputs-json for the same key")
	require.Equal(t, float64(3), inst.Variables["count"], "typed --inputs-json values stay typed")
	require.Equal(t, instance.PriorityHigh, inst.Priority)
}

func TestArbInstanceTriggerInputsJSONFromFileAndStdin(t *testing.T) {
	srv := startArbServer(t)
	fromFile := triggerCLIRun(t, srv, "--inputs-json", "@"+writeArbTempFile(t, "inputs.json", `{"topic":"from-file","count":7}`))
	inst := waitArbInstanceState(t, srv.DS, fromFile, instance.StateCompleted)
	require.Equal(t, "from-file", inst.Variables["topic"])
	require.Equal(t, float64(7), inst.Variables["count"])
	stdout, stderr, code := runArb(t, srv.URL, `{"topic":"from-stdin"}`, nil, "instance", "trigger", "cli-run", "--inputs-json", "-", "--quiet")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	fromStdin, err := uuid.Parse(strings.TrimSuffix(stdout, "\n"))
	require.NoError(t, err)
	inst = waitArbInstanceState(t, srv.DS, fromStdin, instance.StateCompleted)
	require.Equal(t, "from-stdin", inst.Variables["topic"])
}

func TestArbInstanceTriggerMissingRequiredInputIsRejected(t *testing.T) {
	srv := startArbServer(t)
	_, stderr, code := runArb(t, srv.URL, cliRunManifest, nil, "workflow", "create", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "trigger", "cli-run")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "instance_trigger", map[string]string{"name": "cli-run"})
	require.Equal(t, 400, ex.Status)
	require.Equal(t, arbcli.ExitRejected, code)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	runs, err := srv.DS.instanceRepo.List(context.Background(), instance.ListFilters{Unconstrained: true, Limit: 1})
	require.NoError(t, err)
	require.Empty(t, runs, "rejected trigger must not create a run")
}

func TestArbInstanceReadCommandsMirrorREST(t *testing.T) {
	srv := startArbServer(t)
	id := triggerCLIRun(t, srv, "--input", "topic=reads")
	waitArbInstanceState(t, srv.DS, id, instance.StateCompleted)
	idParams := map[string]string{"id": id.String()}
	cases := []struct {
		args   []string
		tool   string
		params map[string]string
		query  string
		want   string
	}{
		{[]string{"instance", "get", id.String()}, "instance_get", idParams, "", id.String()},
		{[]string{"instance", "list", "--workflow-name", "cli-run", "--state", "completed", "--limit", "5", "--offset", "0"}, "instance_list", nil, "limit=5&offset=0&state=completed&workflowName=cli-run", id.String()},
		{[]string{"trace", "get", id.String(), "--limit", "1", "--offset", "0"}, "trace_get", idParams, "limit=1&offset=0", `"start"`},
		{[]string{"trace", "get-node", id.String(), "start"}, "trace_get_node", map[string]string{"id": id.String(), "nodeId": "start"}, "", `"start"`},
		{[]string{"trace", "interventions", id.String(), "--limit", "1", "--offset", "0"}, "trace_interventions", idParams, "limit=1&offset=0", ""},
		{[]string{"variables", "get", id.String()}, "variables_get", idParams, "", `"reads"`},
		{[]string{"variables", "history", id.String(), "--limit", "1", "--offset", "0"}, "variables_history", idParams, "limit=1&offset=0", ""},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args[:2], " "), func(t *testing.T) {
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, "", nil, tc.args...)
			ex := srv.LastAPI(t)
			requireArbBinding(t, ex, tc.tool, tc.params)
			if tc.query != "" {
				require.Equal(t, tc.query, ex.RawQuery)
			}
			requireArbMirrorsREST(t, ex, stdout, stderr, code)
			require.Equal(t, arbcli.ExitOK, code)
			require.Contains(t, stdout, tc.want)
		})
	}
}

func TestArbInstanceRecordWindowsMatchUnwindowedResults(t *testing.T) {
	srv := startArbServer(t)
	id := triggerCLIRun(t, srv, "--input", "topic=windows")
	waitArbInstanceState(t, srv.DS, id, instance.StateCompleted)
	// Populate every collection so an empty producer or ignored window cannot pass.
	ctx := context.Background()
	at := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	interventions := adaptsqlite.NewInterventionRepo(srv.DS.db)
	for i, recordID := range ids {
		node := fmt.Sprintf("window-record-%d", i)
		stamp := at.Add(time.Duration(i) * time.Second)
		require.NoError(t, srv.DS.nodeExecRepo.Create(ctx, &instance.NodeExecution{
			ID: recordID, InstanceID: id, NodeID: node, Attempt: 1,
			Status: instance.NodeStatusSucceeded, Output: map[string]any{"marker": node}, StartedAt: stamp,
		}))
		require.NoError(t, srv.DS.snapshotRepo.Create(ctx, &instance.VariableSnapshot{
			ID: recordID, InstanceID: id, NodeID: node, Variables: map[string]any{"marker": node},
		}))
		_, err := srv.DS.db.Exec(`UPDATE variable_snapshots SET captured_at = ? WHERE id = ?`, stamp.Format(time.RFC3339), recordID.String())
		require.NoError(t, err)
		require.NoError(t, interventions.Create(ctx, &instance.Intervention{
			ID: recordID, InstanceID: id, ActorUserID: localDefaultUser, Action: node, CreatedAt: stamp,
		}))
		_, err = srv.DS.db.Exec(`UPDATE instance_interventions SET created_at = ? WHERE id = ?`, stamp.Format(time.RFC3339), recordID.String())
		require.NoError(t, err)
	}
	for _, path := range [][]string{{"trace", "get"}, {"trace", "interventions"}, {"variables", "history"}} {
		args := append(append([]string{}, path...), id.String())
		full, stderr, code := runArb(t, srv.URL, "", nil, args...)
		require.Equal(t, arbcli.ExitOK, code, stderr)
		var records []json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(full), &records))
		require.GreaterOrEqual(t, len(records), len(ids))
		for i, recordID := range ids {
			require.Contains(t, string(records[i]), recordID.String())
			require.Contains(t, string(records[i]), fmt.Sprintf("window-record-%d", i))
		}
		srv.Reset()
		paged, stderr, code := runArb(t, srv.URL, "", nil, append(args, "--limit", "1", "--offset", "1")...)
		require.Equal(t, arbcli.ExitOK, code, stderr)
		require.Equal(t, "limit=1&offset=1", srv.LastAPI(t).RawQuery)
		want := records[1:2]
		body, err := json.Marshal(want)
		require.NoError(t, err)
		require.JSONEq(t, string(body), paged)
		srv.Reset()
		_, stderr, code = runArb(t, srv.URL, "", nil, append(args, "--limit", "0")...)
		require.Equal(t, arbcli.ExitUsage, code, stderr)
		requireNoArbRequests(t, srv)
	}
}

func TestArbInstanceLifecycleCommandsReachTheirRoutes(t *testing.T) {
	srv := startArbServer(t)
	id := triggerCLIRun(t, srv, "--input", "topic=lifecycle")
	waitArbInstanceState(t, srv.DS, id, instance.StateCompleted)
	idParams := map[string]string{"id": id.String()}
	cases := []struct {
		args []string
		tool string
		body map[string]any
	}{
		{[]string{"instance", "pause", id.String()}, "instance_pause", nil},
		{[]string{"instance", "resume", id.String()}, "instance_resume", nil},
		{[]string{"instance", "cancel", id.String()}, "instance_cancel", nil},
		{[]string{"instance", "retry", id.String(), "--input", "topic=again"}, "instance_retry", map[string]any{"variables": map[string]any{"topic": "again"}}},
		{[]string{"instance", "set-priority", id.String(), "--priority", "low"}, "instance_set_priority", map[string]any{"priority": "low"}},
		{[]string{"instance", "rerun", id.String()}, "instance_rerun", nil},
	}
	for _, tc := range cases {
		t.Run(tc.args[1], func(t *testing.T) {
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, "", nil, tc.args...)
			ex := srv.LastAPI(t)
			requireArbBinding(t, ex, tc.tool, idParams)
			if tc.body != nil {
				require.Equal(t, tc.body, arbBodyJSON(t, ex))
			}
			requireArbMirrorsREST(t, ex, stdout, stderr, code)
			stored := waitArbInstanceState(t, srv.DS, id, instance.StateCompleted)
			require.Equal(t, "lifecycle", stored.Variables["topic"])
			require.Equal(t, instance.PriorityNormal, stored.Priority)
			if tc.tool == "instance_rerun" {
				require.Equal(t, 201, ex.Status)
				var receipt struct {
					InstanceID string `json:"instanceId"`
				}
				require.NoError(t, json.Unmarshal([]byte(stdout), &receipt))
				newID, err := uuid.Parse(receipt.InstanceID)
				require.NoError(t, err)
				require.NotEqual(t, id, newID)
				rerun := waitArbInstanceState(t, srv.DS, newID, instance.StateCompleted)
				require.Equal(t, stored.WorkflowName, rerun.WorkflowName)
				require.Equal(t, stored.OriginalVariables, rerun.OriginalVariables)
			} else {
				require.Equal(t, 409, ex.Status, "a terminal run must reject this lifecycle operation")
				require.Equal(t, "CONFLICT", decodeArbError(t, stderr).Code)
				// Read room for a second run so an unwanted creation is observable.
				runs, err := srv.DS.instanceRepo.List(context.Background(), instance.ListFilters{Unconstrained: true, Limit: 2})
				require.NoError(t, err)
				require.Len(t, runs, 1, "rejected lifecycle operation must not create a run")
			}
		})
	}
}

func TestArbInstanceRerunQuietCreatesNewRunWithOriginalInputs(t *testing.T) {
	srv := startArbServer(t)
	id := triggerCLIRun(t, srv, "--inputs-json", `{"topic":"rerun-original","count":9}`)
	original := waitArbInstanceState(t, srv.DS, id, instance.StateCompleted)
	// Rerun must use the immutable inputs, not the final variables.
	require.NoError(t, srv.DS.instanceRepo.UpdateVariables(context.Background(), id, map[string]any{"topic": "changed"}))
	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "rerun", id.String(), "--quiet")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Empty(t, stderr)
	newID, err := uuid.Parse(strings.TrimSuffix(stdout, "\n"))
	require.NoError(t, err)
	require.Equal(t, newID.String()+"\n", stdout, "stdout is only the new UUID")
	require.NotEqual(t, id, newID)
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "instance_rerun", map[string]string{"id": id.String()})
	var receipt struct {
		InstanceID string `json:"instanceId"`
	}
	require.NoError(t, json.Unmarshal(ex.RespBody, &receipt))
	require.Equal(t, newID.String(), receipt.InstanceID)
	rerun := waitArbInstanceState(t, srv.DS, newID, instance.StateCompleted)
	require.Equal(t, original.WorkflowName, rerun.WorkflowName)
	require.Equal(t, original.OriginalVariables, rerun.OriginalVariables)
	require.Equal(t, "rerun-original", rerun.Variables["topic"])
	require.Equal(t, original.Variables["count"], rerun.Variables["count"])
}

func TestArbInstanceRerunQuietRejectsNonterminalWithoutNewRun(t *testing.T) {
	srv := startArbServer(t)
	id, _ := seedInteractiveWait(t, srv.DS)
	ctx := context.Background()
	before, err := srv.DS.instanceRepo.List(ctx, instance.ListFilters{Unconstrained: true, Limit: 2})
	require.NoError(t, err)
	require.Len(t, before, 1)
	require.Equal(t, id, before[0].ID)
	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "rerun", id.String(), "--quiet")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "instance_rerun", map[string]string{"id": id.String()})
	require.Equal(t, 409, ex.Status)
	require.Equal(t, arbcli.ExitRejected, code)
	require.Empty(t, stdout)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	after, err := srv.DS.instanceRepo.List(ctx, instance.ListFilters{Unconstrained: true, Limit: 2})
	require.NoError(t, err)
	require.Equal(t, before, after, "rejected rerun must leave all stored runs unchanged")
}

func TestArbInstanceLayoutRetrySendsExpectedRevision(t *testing.T) {
	srv := startArbServer(t)
	id := triggerCLIRun(t, srv, "--input", "topic=layout")
	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "layout", "retry", id.String(), "--expected-revision", "rev-from-snapshot")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "instance_layout_retry", map[string]string{"id": id.String()})
	require.Equal(t, map[string]any{"expectedRevision": "rev-from-snapshot"}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
}

// seedInteractiveWait persists the same conversation record used by the engine.
func seedInteractiveWait(t *testing.T, ds *domainStack) (uuid.UUID, map[string]any) {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	conversation := map[string]any{"messages": []any{
		map[string]any{"role": "assistant", "content": "What should the summary cover?"},
		map[string]any{"role": "user", "content": "Only the synthetic fixture."},
	}}
	snapshot := map[string]any{
		"name": "cli-talk", "description": "interactive fixture", "inputs": []any{}, "edges": []any{},
		"nodes": []any{map[string]any{
			"id": "talk", "type": "interactive_agent", "entrypoint": true,
			"config": map[string]any{"model_profile": "default-agent"},
		}},
	}
	require.NoError(t, ds.instanceRepo.Create(ctx, &instance.Instance{
		ModelPins: map[string]string{}, ModelPinsVersion: instance.ModelPinsVersionSnapshot,
		ID: id, OwnerID: localDefaultUser, WorkflowName: "cli-talk", WorkflowSnapshot: snapshot,
		State: instance.StateWaiting, Priority: instance.PriorityNormal,
		Variables: map[string]any{}, Visibility: instance.VisibilityPrivate,
	}))
	require.NoError(t, ds.instanceRepo.UpdateCurrentNode(ctx, id, "talk"))
	require.NoError(t, ds.nodeExecRepo.Create(ctx, &instance.NodeExecution{
		ID: uuid.New(), InstanceID: id, NodeID: "talk", Attempt: 1,
		Status: instance.NodeStatusSucceeded, LLMConversation: conversation, StartedAt: time.Now().UTC(),
	}))
	return id, conversation
}

func TestArbInteractiveHistoryPrintsConversation(t *testing.T) {
	srv := startArbServer(t)
	id, conversation := seedInteractiveWait(t, srv.DS)
	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "interactive", "history", id.String())
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "interactive_get_history", map[string]string{"id": id.String()})
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	var history struct {
		InstanceID   string         `json:"instanceId"`
		NodeID       string         `json:"nodeId"`
		Conversation map[string]any `json:"conversation"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &history))
	require.Equal(t, id.String(), history.InstanceID)
	require.Equal(t, "talk", history.NodeID)
	require.Equal(t, conversation, history.Conversation, "arb prints the stored conversation")
	res := callMCPTool(t, newMCPServer(srv.DS), adminCtxForLocalUser(t, srv.DS), "interactive_get_history", map[string]any{"instanceId": id.String()})
	require.False(t, res.IsError, mcpText(t, res))
	got, err := json.Marshal(history)
	require.NoError(t, err)
	require.JSONEq(t, mcpText(t, res), string(got), "the CLI and MCP see the same canonical history, including the conversation")
}

func TestArbInteractiveEndAndAbandonReachTheirRoutes(t *testing.T) {
	srv := startArbServer(t)
	id := triggerCLIRun(t, srv, "--input", "topic=not-interactive")
	waitArbInstanceState(t, srv.DS, id, instance.StateCompleted)
	for _, tc := range []struct {
		verb string
		tool string
	}{
		{"end", "interactive_end_session"}, {"abandon", "interactive_abandon_session"},
	} {
		t.Run(tc.verb, func(t *testing.T) {
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, "", nil, "interactive", tc.verb, id.String())
			ex := srv.LastAPI(t)
			requireArbBinding(t, ex, tc.tool, map[string]string{"id": id.String()})
			require.GreaterOrEqual(t, ex.Status, 400, "a finished run has no interactive session")
			requireArbMirrorsREST(t, ex, stdout, stderr, code)
		})
	}
}

func TestArbInstanceIdentifierErrors(t *testing.T) {
	srv := startArbServer(t)
	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "get", uuid.New().String())
	ex := srv.LastAPI(t)
	require.Equal(t, 404, ex.Status)
	require.Equal(t, arbcli.ExitNotFound, code)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "instance", "get", "not-a-uuid")
	ex = srv.LastAPI(t)
	require.Equal(t, 400, ex.Status)
	require.Equal(t, arbcli.ExitRejected, code)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
}

func TestArbInstanceUsageErrorsSendNoRequest(t *testing.T) {
	srv := startArbServer(t)
	id := uuid.New().String()
	cases := []struct {
		name  string
		stdin string
		args  []string
	}{
		{"missing id", "", []string{"instance", "get"}},
		{"missing node id", "", []string{"trace", "get-node", id}},
		{"missing required priority", "", []string{"instance", "set-priority", id}},
		{"non-numeric limit", "", []string{"instance", "list", "--limit", "ten"}},
		{"negative offset", "", []string{"instance", "list", "--offset", "-1"}},
		{"input without equals", "", []string{"instance", "trigger", "cli-run", "--input", "topic"}},
		{"invalid inputs json", "", []string{"instance", "trigger", "cli-run", "--inputs-json", "{bad"}},
		{"invalid inputs json on stdin", "[1,", []string{"instance", "trigger", "cli-run", "--inputs-json", "-"}},
		{"inputs json not an object", "", []string{"instance", "trigger", "cli-run", "--inputs-json", "[1,2]"}},
		{"unreadable inputs file", "", []string{"instance", "trigger", "cli-run", "--inputs-json", "@" + t.TempDir() + "/absent.json"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, tc.stdin, nil, tc.args...)
			require.Equal(t, arbcli.ExitUsage, code, stderr)
			require.Empty(t, stdout)
			require.Equal(t, "USAGE", decodeArbError(t, stderr).Code)
			requireNoArbRequests(t, srv)
		})
	}
}

func TestArbInstanceCommandsMatchMCPSchema(t *testing.T) {
	requireArbCommandsMatchMCP(t,
		"instance_list", "instance_get", "instance_trigger", "instance_pause", "instance_resume",
		"instance_cancel", "instance_retry", "instance_rerun", "instance_set_priority",
		"instance_layout_retry", "trace_get", "trace_get_node", "trace_interventions",
		"variables_get", "variables_history", "interactive_get_history",
		"interactive_end_session", "interactive_abandon_session",
	)
}
