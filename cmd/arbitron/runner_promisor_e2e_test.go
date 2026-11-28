package main

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/runner"
	"github.com/arbitron/arbitron/domain/runneragent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const p3PromisorManifest = `{
  "name": "p3-promisor",
  "description": "missing promisor objects pin real workspace steps until repaired locally",
  "inputs": [],
  "nodes": [
    {"id": "clone", "type": "tool_call", "entrypoint": true,
     "config": {"portable": true, "command": "sh", "args": ["-c", "git clone -q --filter=blob:none --no-checkout \"file://$1\" repo && printf kept > kept.txt && touch \"$2/cloned.reached\"; while [ ! -f \"$2/cloned.release\" ]; do sleep .05; done; printf '{}'", "sh", "{{origin}}", "{{gateDir}}"]}},
    {"id": "missing", "type": "tool_call",
     "config": {"portable": true, "command": "sh", "args": ["-c", "printf local-progress > missing.txt; touch \"$1/missing.reached\"; while [ ! -f \"$1/missing.release\" ]; do sleep .05; done; printf '{}'", "sh", "{{gateDir}}"]}},
    {"id": "heal", "type": "tool_call",
     "config": {"portable": true, "command": "sh", "args": ["-c", "touch \"$2/heal.reached\"; while [ ! -f \"$2/heal.release\" ]; do sleep .05; done; git --git-dir=\"$1\" cat-file blob HEAD:big.txt > repair.blob && git -C repo hash-object -w --stdin < repair.blob >/dev/null && rm repair.blob && printf portable-progress > healed.txt && printf '{}'", "sh", "{{origin}}", "{{gateDir}}"]}},
    {"id": "tail", "type": "tool_call",
     "config": {"command": "sh", "args": ["-c", "touch \"$1/promisor.reached\"; while [ ! -f \"$1/promisor.release\" ]; do sleep .05; done; printf '{}'", "sh", "{{gateDir}}"]}}
  ],
  "edges": [{"source": "clone", "target": "missing"}, {"source": "missing", "target": "heal"}, {"source": "heal", "target": "tail"}]
}`

const p3PromisorControlManifest = `{
  "name": "p3-promisor-control", "description": "prove the remote runner can execute a portable process",
  "inputs": [], "nodes": [{"id": "control", "type": "tool_call", "entrypoint": true,
    "config": {"portable": true, "command": "sh", "args": ["-c", "printf remote > control.txt; printf '{}' "]}}], "edges": []
}`

func TestPhase3E2E_PromisorRepoStaysOnBuiltInWithoutFailure(t *testing.T) {
	origin := p3PartialOrigin(t)
	tracePath := filepath.Join(t.TempDir(), "git-trace.jsonl")
	t.Setenv("GIT_TRACE2_EVENT", tracePath)
	st := bootP3Stack(t, map[string]p3Workflow{
		"p3-promisor":         {manifest: p3PromisorManifest},
		"p3-promisor-control": {manifest: p3PromisorControlManifest},
	}, "")
	t.Cleanup(func() {
		for _, gate := range []string{"cloned", "missing", "heal", "promisor"} {
			st.release(t, gate)
		}
	})
	ctx := adminCtxForLocalUser(t, st.ds)
	id, _, err := st.ds.eng.Trigger(ctx, "p3-promisor", map[string]any{"origin": origin, "gateDir": st.gateDir}, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	st.awaitFile(t, "cloned.reached", 30*time.Second)

	// Connect before the clone's completion prepares its checkpoint. A real
	// remote process proves this is not a chat-only/ineligible runner fixture.
	remote := startWorkspaceRunner(t, st, "promisor-remote", runneragent.OpProcess)
	code, body := rrDo(t, http.MethodPost, st.srv.URL+"/api/v1/runners/builtin/cordon", nil)
	require.Equal(t, http.StatusNoContent, code, string(body))
	control, _, err := st.ds.eng.Trigger(ctx, "p3-promisor-control", map[string]any{}, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, control)
	p3RequireCompleted(t, st.ds, control, 30*time.Second)
	assert.Equal(t, []string{remote.id}, p3CompletedOn(t, st.ds, control, "control"))
	snapshot, err := st.ds.runners.registry.Snapshot(ctx)
	require.NoError(t, err)
	assert.Zero(t, snapshot.SlotsInUse[runner.RunnerID(remote.id)], "the eligible remote is idle before missing-object publication")
	code, body = rrDo(t, http.MethodPost, st.srv.URL+"/api/v1/runners/builtin/uncordon", nil)
	require.Equal(t, http.StatusNoContent, code, string(body))
	st.release(t, "cloned")
	st.awaitFile(t, "missing.reached", 30*time.Second)

	assert.Equal(t, []string{runner.NonPortablePromisorReason}, rrStrings(t, st.ds,
		`SELECT non_portable_reason FROM workspace_homes WHERE run_id = ?`, id.String()))
	cloneLocal := p3LocalCheckpoint(t, st, id.String())
	require.False(t, cloneLocal.IsZero(), "the real missing-object signal produces a durable local recovery base")
	before, ok, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, ok, "the initial empty workspace has a portable baseline")
	assert.Empty(t, rrStrings(t, st.ds, `SELECT c.job_id FROM workspace_checkpoints c
		JOIN runner_jobs j ON j.id = c.job_id WHERE j.run_id = ? AND j.node_id = 'clone'`, id.String()),
		"missing objects must not produce a portable candidate")

	st.release(t, "missing")
	st.awaitFile(t, "heal.reached", 30*time.Second)
	missingLocal := p3LocalCheckpoint(t, st, id.String())
	assert.Greater(t, missingLocal.Version, cloneLocal.Version, "the next built-in step commits new local progress")
	still, ok, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, before, still, "local progress never advances the portable pointer")
	for _, node := range []string{"clone", "missing"} {
		assert.Equal(t, []string{string(runner.BuiltInRunnerID)}, p3CompletedOn(t, st.ds, id, node))
	}
	st.release(t, "heal")
	st.awaitFile(t, "promisor.reached", 30*time.Second)
	for _, node := range []string{"missing", "heal"} {
		reasons := rrStrings(t, st.ds, `SELECT placement_reason FROM node_executions WHERE instance_id = ? AND node_id = ?`, id.String(), node)
		require.Len(t, reasons, 1)
		assert.Contains(t, reasons[0], "non_portable: "+runner.NonPortablePromisorReason)
	}
	assert.Equal(t, []string{""}, rrStrings(t, st.ds, `SELECT non_portable_reason FROM workspace_homes WHERE run_id = ?`, id.String()),
		"successful portable publication automatically clears the marker")
	assert.Equal(t, []string{""}, rrStrings(t, st.ds, `SELECT local_checkpoint FROM workspace_homes WHERE run_id = ?`, id.String()))
	latest, ok, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Greater(t, latest.Version, before.Version)
	assert.Equal(t, []string{latest.String()}, rrStrings(t, st.ds, `SELECT o.checkpoint_ref FROM step_commit_operations o
		JOIN runner_jobs j ON j.id = o.job_id JOIN workspace_checkpoints c ON c.job_id = j.id
		WHERE j.run_id = ? AND j.node_id = 'heal' AND j.state = 'completed' AND c.state = 'committed'
		AND o.job_runner_id = j.runner_id AND o.job_generation = j.generation AND c.job_generation = j.generation
		AND c.resource_key = o.resource_key AND c.resource_owner = o.resource_owner
		AND c.resource_generation = o.resource_generation AND c.resource_token = o.resource_token`, id.String()),
		"the healed artifact is linked to the real step/job/resource commit")
	dst := filepath.Join(t.TempDir(), "portable")
	require.NoError(t, st.ds.mobility.Checkpoints.Restore(ctx, latest, dst))
	for path, want := range map[string]string{"kept.txt": "kept", "missing.txt": "local-progress", "healed.txt": "portable-progress"} {
		data, err := os.ReadFile(filepath.Join(dst, path))
		require.NoError(t, err)
		assert.Equal(t, want, string(data), "restored process bytes: %s", path)
	}
	cmd := exec.Command("git", "-c", "protocol.allow=never", "-C", filepath.Join(dst, "repo"), "cat-file", "blob", "HEAD:big.txt")
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
	blob, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", blob)
	assert.Equal(t, "blob that stays on the promisor remote", string(blob))

	st.release(t, "promisor")
	p3RequireCompleted(t, st.ds, id, 30*time.Second)
	for _, node := range []string{"clone", "missing", "heal", "tail"} {
		assert.Equal(t, []string{string(runner.BuiltInRunnerID)}, p3CompletedOn(t, st.ds, id, node))
	}
	assert.Empty(t, rrStrings(t, st.ds, `SELECT id FROM runner_jobs WHERE run_id = ? AND state != 'completed'`, id.String()))
	assert.NoDirExists(t, remote.localCopy(id), "the non-portable run never transfers to the idle remote")

	// Observe the actual production Git commands, not an injected store fake.
	trace, err := os.ReadFile(tracePath)
	require.NoError(t, err)
	var commands, closureChecks int
	for _, line := range strings.Split(strings.TrimSpace(string(trace)), "\n") {
		var event struct {
			Event string   `json:"event"`
			Argv  []string `json:"argv"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &event))
		if event.Event == "start" || event.Event == "child_start" {
			commands++
			assert.NotContains(t, event.Argv, "fetch", "checkpointing must never fetch: %v", event.Argv)
			for _, arg := range event.Argv {
				if arg == "rev-list" {
					assert.Contains(t, event.Argv, "protocol.allow=never")
					closureChecks++
					break
				}
			}
		}
	}
	assert.Positive(t, commands, "the recorder must observe real Git invocations")
	assert.Positive(t, closureChecks, "the recorder must observe production object-closure checks, not just the restore probe")
}
