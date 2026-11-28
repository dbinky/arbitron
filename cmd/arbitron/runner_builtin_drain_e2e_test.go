package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/arbitron/arbitron/domain/runneragent"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const p3BuiltinDrainManifest = `{
  "name": "p3-builtin-drain", "description": "commit a built-in writer then await a child",
  "inputs": [],
  "nodes": [
    {"id": "writer", "type": "tool_call", "entrypoint": true,
     "config": {"portable": true, "command": "sh", "args": ["-c", "printf in-flight > drain.txt; touch \"$1/writer.reached\"; while [ ! -f \"$1/writer.release\" ]; do sleep .05; done; printf committed-on-builtin > drain.txt; printf '{}'", "sh", "{{gateDir}}"]}},
    {"id": "wait", "type": "spawn_workflow",
     "config": {"childWorkflow": "p3-gate-child", "spawnMode": "wait_for_child", "inputs": {"gateDir": "{{gateDir}}"}}},
    {"id": "done", "type": "transform", "config": {"operations": [{"variable": "branch", "operation": "set", "value": "success"}]}},
    {"id": "failed", "type": "transform", "config": {"operations": [{"variable": "branch", "operation": "set", "value": "failure"}]}}
  ],
  "edges": [{"source": "writer", "target": "wait"}, {"source": "wait", "target": "done", "output": "success"}, {"source": "wait", "target": "failed", "output": "failure"}]
}`

func TestPhase3E2E_BuiltInDrainMovesOnlyAfterTargetReady(t *testing.T) {
	p3BuiltinDrainIsolateCodex(t)
	// The child holds the parent at a committed boundary, but must itself be
	// remote eligible: draining forbids NEW built-in assignments, not just moves.
	child := strings.Replace(p3GateChildManifest, `"config": {"command": "sh"`, `"config": {"portable": true, "command": "sh"`, 1)
	st := bootP3Stack(t, map[string]p3Workflow{
		"p3-builtin-drain":    {manifest: p3BuiltinDrainManifest},
		"p3-gate-child":       {manifest: child},
		"p3-promisor-control": {manifest: p3PromisorControlManifest},
	}, "")
	t.Cleanup(func() { st.release(t, "writer"); st.release(t, "child") })
	ctx := adminCtxForLocalUser(t, st.ds)
	limit := 2
	_, err := st.ds.runners.service.Update(ctx, runner.BuiltInRunnerID, runner.RunnerConfigPatch{StepLimit: &limit})
	require.NoError(t, err)
	id, _, err := st.ds.eng.Trigger(ctx, "p3-builtin-drain", map[string]any{"gateDir": st.gateDir}, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	st.awaitFile(t, "writer.reached", 30*time.Second)
	jobs, err := st.ds.runners.ledger.ListByRun(ctx, id)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	writer := jobs[0]
	require.Equal(t, runner.BuiltInRunnerID, writer.RunnerID)
	base, found, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, found)
	home, err := st.ds.mobility.Homes.GetHome(ctx, id)
	require.NoError(t, err)
	target := startWorkspaceRunner(t, st, "builtin-drain-target", runneragent.OpProcess)

	code, body := rrDo(t, http.MethodPost, st.srv.URL+"/api/v1/runners/builtin/drain", nil)
	require.Equal(t, http.StatusOK, code, string(body))
	view := p3BuiltinDrainView(t, st)
	assert.False(t, view.Drain.Complete)
	assert.Equal(t, 1, view.Drain.ActiveSteps)
	assert.Equal(t, 1, view.Drain.HomedWorkspaces)
	snapshot, err := st.ds.runners.registry.Snapshot(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, snapshot.SlotsInUse[runner.BuiltInRunnerID], "the draining built-in runner still has a spare slot")
	assert.Equal(t, []string{"pending"}, rrStrings(t, st.ds, `SELECT state FROM drain_items WHERE runner_id = 'builtin' AND run_id = ?`, id.String()))
	unchanged, err := st.ds.mobility.Homes.GetHome(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, home, unchanged)

	// A second real workflow must execute remotely while the original built-in
	// process is still running; spare slots do not override the draining flag.
	control, _, err := st.ds.eng.Trigger(ctx, "p3-promisor-control", nil, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, control)
	p3RequireCompleted(t, st.ds, control, 30*time.Second)
	assert.Equal(t, []string{target.id}, p3CompletedOn(t, st.ds, control, "control"))

	entered := make(chan runner.TransferSession, 1)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	original := *st.handler.Load()
	var gated http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/runners/transfers/manifest" {
			session, err := st.ds.mobility.Tokens.Session(r.Context(), r.Header.Get("X-Arbitron-Transfer"), runner.RunnerID(target.id))
			if err == nil && session.RunID == id && session.MaintenanceOperationID != "" {
				select {
				case entered <- session:
				default:
				}
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
		}
		original.ServeHTTP(w, r)
	})
	st.handler.Store(&gated)
	st.release(t, "writer")
	var session runner.TransferSession
	select {
	case session = <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("built-in drain never requested the target's checkpoint")
	}
	defer func() {
		unblock()
		assert.Eventually(t, func() bool {
			return errors.Is(st.ds.mobility.Leases.Check(context.Background(), session.Resource), runner.ErrResourceFenced)
		}, 20*time.Second, 50*time.Millisecond, "join the transfer before stopping its runner")
	}()
	ref, found, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, found)
	assert.Greater(t, ref.Version, base.Version)
	assert.Equal(t, []string{ref.String()}, rrStrings(t, st.ds, `SELECT checkpoint_ref FROM step_commit_operations WHERE job_id = ? AND job_generation = ?`, writer.ID.String(), writer.Generation))
	assert.Equal(t, ref.String(), session.BaseRef)
	assert.Equal(t, uuid.Nil, session.JobID)
	assert.Equal(t, runner.TransferPull, session.Direction)
	assert.Equal(t, "run:"+id.String(), session.Resource.Key)
	assert.Equal(t, target.id, session.Resource.Owner)
	assert.Equal(t, runner.PullOperationID(session.Resource), session.MaintenanceOperationID)
	require.NoError(t, st.ds.mobility.Leases.Check(ctx, session.Resource))
	unchanged, err = st.ds.mobility.Homes.GetHome(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, home.RunnerID, unchanged.RunnerID)
	assert.Equal(t, home.Generation, unchanged.Generation)
	view = p3BuiltinDrainView(t, st)
	assert.False(t, view.Drain.Complete, "missing target receipt cannot complete the built-in drain")
	assert.Equal(t, 1, view.Drain.HomedWorkspaces)
	assert.Empty(t, rrStrings(t, st.ds, `SELECT kind FROM pool_events WHERE runner_id = 'builtin' AND kind = ?`, runner.EventRunnerDrained))
	require.NoFileExists(t, filepath.Join(target.localCopy(id), "drain.txt"))
	data, err := os.ReadFile(filepath.Join(st.workspaceDir, "instances", id.String(), "drain.txt"))
	require.NoError(t, err)
	assert.Equal(t, "committed-on-builtin", string(data))
	unblock()
	require.Eventually(t, func() bool {
		r, ok := rrRunner(st.srv, "builtin")
		if !ok {
			return false
		}
		d, ok := r["drain"].(map[string]any)
		return ok && d["complete"] == true
	}, 40*time.Second, 50*time.Millisecond)
	data, err = os.ReadFile(filepath.Join(target.localCopy(id), "drain.txt"))
	require.NoError(t, err, "SINK: exact committed bytes exist when built-in drain completes")
	assert.Equal(t, "committed-on-builtin", string(data))
	moved, err := st.ds.mobility.Homes.GetHome(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, runner.RunnerID(target.id), moved.RunnerID)
	assert.Equal(t, home.Generation+1, moved.Generation)
	latest, found, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, ref, latest, "draining transfers the exact committed artifact without publishing another version")
	assert.Equal(t, []string{session.MaintenanceOperationID}, rrStrings(t, st.ds, `SELECT operation_id FROM home_moves WHERE run_id = ? AND to_runner = ?`, id.String(), target.id))
	assert.Equal(t, []string{"done"}, rrStrings(t, st.ds, `SELECT state FROM drain_items WHERE runner_id = 'builtin' AND run_id = ?`, id.String()))
	assert.Empty(t, rrStrings(t, st.ds, `SELECT id FROM runner_jobs WHERE run_id = ? AND runner_id != 'builtin'`, id.String()), "no later parent execution fetched the target bytes")
	st.awaitFile(t, "child.reached", 30*time.Second)
	require.NoFileExists(t, filepath.Join(st.gateDir, "child.release"))
	st.release(t, "child")
	p3RequireCompleted(t, st.ds, id, 30*time.Second)
	assert.Equal(t, []string{writer.ID.String()}, rrStrings(t, st.ds, `SELECT id FROM runner_jobs WHERE runner_id = 'builtin' ORDER BY created_at`), "draining admits no new built-in assignment")
}

// These scenarios use process/Claude producers only. Starting the real root
// must not discover or probe a developer's unrelated host Codex account.
func p3BuiltinDrainIsolateCodex(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\nexit 1\n"), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CODEX_HOME", t.TempDir())
}

type p3DrainView struct {
	Drain struct {
		ActiveSteps     int  `json:"activeSteps"`
		HomedWorkspaces int  `json:"homedWorkspaces"`
		Sessions        int  `json:"sessions"`
		Complete        bool `json:"complete"`
		Blocked         []struct {
			Kind   string `json:"kind"`
			RunID  string `json:"runId"`
			Group  string `json:"group"`
			Reason string `json:"reason"`
		} `json:"blocked"`
	} `json:"drain"`
}

func p3BuiltinDrainView(t *testing.T, st *p3Stack) p3DrainView {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(st.srv.URL + "/api/v1/runners/builtin")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var view p3DrainView
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&view))
	return view
}

func TestPhase3E2E_BuiltInDrainKeepsNonPortableHome(t *testing.T) {
	p3BuiltinDrainIsolateCodex(t)
	manifest := strings.Replace(p3BuiltinDrainManifest, "printf in-flight > drain.txt;", `git clone -q --filter=blob:none --no-checkout \"file://$2\" repo && printf in-flight > drain.txt;`, 1)
	manifest = strings.Replace(manifest, `"sh", "{{gateDir}}"]`, `"sh", "{{gateDir}}", "{{origin}}"]`, 1)
	st := bootP3Stack(t, map[string]p3Workflow{
		"p3-builtin-drain": {manifest: manifest},
		"p3-gate-child":    {manifest: p3GateChildManifest},
	}, "")
	t.Cleanup(func() { st.release(t, "writer"); st.release(t, "child") })
	ctx := adminCtxForLocalUser(t, st.ds)
	id, _, err := st.ds.eng.Trigger(ctx, "p3-builtin-drain", map[string]any{"gateDir": st.gateDir, "origin": p3PartialOrigin(t)}, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	st.awaitFile(t, "writer.reached", 30*time.Second)
	st.release(t, "writer")
	st.awaitFile(t, "child.reached", 30*time.Second)
	home, err := st.ds.mobility.Homes.GetHome(ctx, id)
	require.NoError(t, err)
	require.Equal(t, runner.NonPortablePromisorReason, home.NonPortableReason)
	local := p3LocalCheckpoint(t, st, id.String())
	require.False(t, local.IsZero(), "real missing objects must produce a local recovery base")
	target := startWorkspaceRunner(t, st, "nonportable-drain-target", runneragent.OpProcess)
	code, body := rrDo(t, http.MethodPost, st.srv.URL+"/api/v1/runners/builtin/drain", nil)
	require.Equal(t, http.StatusOK, code, string(body))
	view := p3BuiltinDrainView(t, st)
	assert.False(t, view.Drain.Complete)
	require.Len(t, view.Drain.Blocked, 1)
	blocker := view.Drain.Blocked[0]
	assert.Equal(t, id.String(), blocker.RunID)
	assert.Contains(t, blocker.Reason, runner.NonPortablePromisorReason)
	assert.Contains(t, blocker.Reason, "never movable")
	assert.Contains(t, blocker.Reason, "local checkpoint")
	assert.Equal(t, []string{blocker.Reason}, rrStrings(t, st.ds, `SELECT reason FROM drain_items WHERE runner_id = 'builtin' AND run_id = ? AND state = 'blocked'`, id.String()))
	current, err := st.ds.mobility.Homes.GetHome(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, home, current)
	assert.Equal(t, local, p3LocalCheckpoint(t, st, id.String()))
	dst := filepath.Join(t.TempDir(), "restored-local")
	require.NoError(t, st.ds.mobility.Local.RestoreLocal(ctx, local, dst))
	data, err := os.ReadFile(filepath.Join(dst, "drain.txt"))
	require.NoError(t, err)
	assert.Equal(t, "committed-on-builtin", string(data), "the blocker preserves a usable real local recovery copy")
	assert.NoDirExists(t, target.localCopy(id))
	assert.Empty(t, rrStrings(t, st.ds, `SELECT maintenance_operation_id FROM transfer_sessions WHERE run_id = ? AND maintenance_operation_id IS NOT NULL`, id.String()))
	assert.Empty(t, rrStrings(t, st.ds, `SELECT kind FROM pool_events WHERE runner_id = 'builtin' AND kind = ?`, runner.EventRunnerDrained))
}

func TestPhase3E2E_BuiltInDrainKeepsPhase3SessionVisible(t *testing.T) {
	p3BuiltinDrainIsolateCodex(t)
	dir := t.TempDir()
	argv, goFile := filepath.Join(dir, "argv"), filepath.Join(dir, "go")
	require.NoError(t, os.WriteFile(goFile, nil, 0o600))
	binary := fakeClaudeBinary(t, dir, argv, goFile)
	ds := bootSinkRoot(t, "llm:\n  binarypath: "+yamlQuote(binary)+"\n", func(ws string) {
		writeWorkflow(t, ws, "drain-session", `{"name":"drain-session","nodes":[
			{"id":"talk","type":"interactive_agent","entrypoint":true,"config":{"model_profile":"drain-agent","templateFile":"templates/p.md","orchestrationFile":"templates/o.md"}}
		],"edges":[]}`)
		writePinTemplate(t, ws, "drain-session")
		require.NoError(t, os.WriteFile(filepath.Join(ws, "users", localDefaultUser.String(), "drain-session", "templates", "o.md"), []byte("Discuss the drain without ending this session."), 0o600))
	})
	ctx := adminCtxForLocalUser(t, ds)
	_, _, err := ds.profileSvc.Create(ctx, provider.Profile{Alias: "drain-agent", Kind: provider.ProfileKindAgent, Backend: "claude-code", Model: "claude-opus-4-1"})
	require.NoError(t, err)
	require.NoError(t, ds.Start(ctx))
	id, _, err := ds.eng.Trigger(ctx, "drain-session", nil, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		i, err := ds.instanceRepo.Get(ctx, id)
		return err == nil && i.State == instance.StateWaiting
	}, 30*time.Second, 50*time.Millisecond)
	assert.Len(t, readArgvLog(t, argv), 1, "a real native first turn produces the session, not a seeded waiting row")
	execution, err := ds.nodeExecRepo.GetByInstanceAndNode(ctx, id, "talk")
	require.NoError(t, err)
	assert.NotEmpty(t, execution.LLMConversation)
	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	defer srv.Close()
	st := &p3Stack{ds: ds, srv: srv}
	code, body := rrDo(t, http.MethodPost, srv.URL+"/api/v1/runners/builtin/drain", nil)
	require.Equal(t, http.StatusOK, code, string(body))
	view := p3BuiltinDrainView(t, st)
	assert.False(t, view.Drain.Complete)
	assert.Equal(t, 1, view.Drain.Sessions)
	require.Len(t, view.Drain.Blocked, 1)
	assert.Equal(t, runner.DrainKindSession, view.Drain.Blocked[0].Kind)
	assert.Contains(t, view.Drain.Blocked[0].Reason, "interactive session")
	assert.Empty(t, rrStrings(t, ds, `SELECT kind FROM pool_events WHERE runner_id = 'builtin' AND kind = ?`, runner.EventRunnerDrained))
	persisted, err := ds.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateWaiting, persisted.State)
	assert.Equal(t, "talk", *persisted.CurrentNodeID)
	still, err := ds.nodeExecRepo.GetByInstanceAndNode(ctx, id, "talk")
	require.NoError(t, err)
	assert.Equal(t, execution.LLMConversation, still.LLMConversation, "draining never abandons the durable session")
	isErr, text := mcpToolCallerAs(t, ds, ctx)("runner_get", map[string]any{"id": "builtin"})
	require.False(t, isErr, text)
	var mcpView p3DrainView
	require.NoError(t, json.Unmarshal([]byte(text), &mcpView))
	assert.Equal(t, view, mcpView)
}

func TestPhase3E2E_LocalOnlyDrainShowsCapacityBlocker(t *testing.T) {
	p3BuiltinDrainIsolateCodex(t)
	st := bootP3Stack(t, map[string]p3Workflow{
		"p3-builtin-drain": {manifest: p3BuiltinDrainManifest},
		"p3-gate-child":    {manifest: p3GateChildManifest},
	}, "")
	t.Cleanup(func() { st.release(t, "writer"); st.release(t, "child") })
	ctx := adminCtxForLocalUser(t, st.ds)
	id, _, err := st.ds.eng.Trigger(ctx, "p3-builtin-drain", map[string]any{"gateDir": st.gateDir}, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	st.awaitFile(t, "writer.reached", 30*time.Second)
	st.release(t, "writer")
	st.awaitFile(t, "child.reached", 30*time.Second)
	home, err := st.ds.mobility.Homes.GetHome(ctx, id)
	require.NoError(t, err)
	ref, found, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, found)

	isErr, text := mcpToolCallerAs(t, st.ds, ctx)("runner_drain", map[string]any{"id": "builtin"})
	require.False(t, isErr, text)
	view := p3BuiltinDrainView(t, st)
	assert.False(t, view.Drain.Complete)
	assert.Equal(t, 1, view.Drain.ActiveSteps)
	require.Len(t, view.Drain.Blocked, 1)
	blocker := view.Drain.Blocked[0]
	assert.Equal(t, runner.DrainKindWorkspace, blocker.Kind)
	assert.Equal(t, id.String(), blocker.RunID)
	assert.NotEmpty(t, blocker.Group)
	assert.Contains(t, blocker.Reason, "no eligible runner")
	assert.Equal(t, []string{blocker.Reason}, rrStrings(t, st.ds, `SELECT reason FROM drain_items WHERE runner_id = 'builtin' AND run_id = ? AND state = 'blocked'`, id.String()), "SINK: the real producer's capacity blocker is durable")
	var mcpView p3DrainView
	isErr, text = mcpToolCallerAs(t, st.ds, ctx)("runner_get", map[string]any{"id": "builtin"})
	require.False(t, isErr, text)
	require.NoError(t, json.Unmarshal([]byte(text), &mcpView))
	assert.Equal(t, view, mcpView, "REST and MCP read the same durable drain")
	current, err := st.ds.mobility.Homes.GetHome(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, home, current)
	latest, found, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, ref, latest)
	data, err := os.ReadFile(filepath.Join(st.workspaceDir, "instances", id.String(), "drain.txt"))
	require.NoError(t, err)
	assert.Equal(t, "committed-on-builtin", string(data))
	assert.Empty(t, rrStrings(t, st.ds, `SELECT kind FROM pool_events WHERE runner_id = 'builtin' AND kind = ?`, runner.EventRunnerDrained))
}
