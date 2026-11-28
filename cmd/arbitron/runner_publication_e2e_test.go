package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const p3PublicationManifest = `{
  "name": "p3-publication",
  "description": "publish real built-in bytes before a held downstream step",
  "inputs": [],
  "nodes": [
    {"id": "seed", "type": "tool_call", "entrypoint": true,
     "config": {"portable": true, "command": "sh", "args": ["-c", "printf original > kept.txt; printf '{\"seed\":\"committed\"}'"]}},
    {"id": "invalid", "type": "tool_call",
     "config": {"portable": true, "command": "sh", "args": ["-c", "printf rejected > kept.txt; printf uncommitted > partial.txt; printf not-json"]},
     "errorBehavior": {"type": "route", "errorNodeId": "tail"}},
    {"id": "tail", "type": "tool_call",
     "config": {"command": "sh", "args": ["-c", "touch \"$1/publication.reached\"; while [ ! -f \"$1/publication.release\" ]; do sleep .05; done; printf '{}'", "sh", "{{gateDir}}"]}}
  ],
  "edges": [{"source": "seed", "target": "invalid"}, {"source": "invalid", "target": "tail"}]
}`

// Stop waiting on failure too, so missing wiring fails the durable/file sinks
// below rather than only timing out while waiting for a downstream marker.
func p3AwaitPublication(t *testing.T, st *p3Stack, id uuid.UUID) {
	t.Helper()
	require.Eventually(t, func() bool {
		if _, err := os.Stat(filepath.Join(st.gateDir, "publication.reached")); err == nil {
			return true
		}
		i, err := st.ds.instanceRepo.Get(context.Background(), id)
		return err == nil && i.State.IsTerminal()
	}, 30*time.Second, 20*time.Millisecond)
}

// Use the real process, dispatcher, completion receipts and SQLite transaction.
// Hold the following step so terminal workspace cleanup cannot hide the sink.
func TestPhase3E2E_BuiltInCandidateLinkedToCommittedStep(t *testing.T) {
	st := bootP3Stack(t, map[string]p3Workflow{"p3-publication": {manifest: p3PublicationManifest}}, "")
	t.Cleanup(func() { st.release(t, "publication") })
	id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-publication", map[string]any{"gateDir": st.gateDir}, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	p3AwaitPublication(t, st, id)

	var jobID, runnerID, checkpoint, state, resourceKey, owner, token string
	var generation, resourceGeneration, version int64
	require.NoError(t, st.ds.db.QueryRow(`SELECT j.id, j.runner_id, j.generation, o.checkpoint_ref,
		c.state, c.version, o.resource_key, o.resource_owner, o.resource_generation, o.resource_token
		FROM runner_jobs j JOIN step_commit_operations o ON o.job_id = j.id
		JOIN workspace_checkpoints c ON c.job_id = j.id AND c.version =
		 (SELECT checkpoint_version FROM workspace_homes WHERE run_id = j.run_id)
		JOIN step_commits s ON s.invocation_id = o.invocation_id
		WHERE j.run_id = ? AND j.node_id = 'seed'
		AND j.state = 'completed' AND j.checkpoint_ref = o.checkpoint_ref
		AND o.job_runner_id = j.runner_id AND o.job_generation = j.generation
		AND c.job_generation = j.generation
		AND c.resource_key = o.resource_key AND c.resource_owner = o.resource_owner
		AND c.resource_generation = o.resource_generation AND c.resource_token = o.resource_token`, id.String()).Scan(
		&jobID, &runnerID, &generation, &checkpoint, &state, &version, &resourceKey, &owner, &resourceGeneration, &token))
	assert.NotEmpty(t, jobID)
	assert.Equal(t, string(runner.BuiltInRunnerID), runnerID)
	assert.Positive(t, generation)
	assert.Equal(t, "committed", state)
	assert.Equal(t, "run:"+id.String(), resourceKey)
	assert.NotEmpty(t, owner)
	assert.Positive(t, resourceGeneration)
	assert.NotEmpty(t, token)
	ref, err := runner.ParseCheckpointRef(checkpoint)
	require.NoError(t, err)
	require.False(t, ref.IsZero())
	assert.Equal(t, version, ref.Version)
	latest, ok, err := st.ds.mobility.Checkpoints.Latest(context.Background(), id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, ref, latest)
	dst := filepath.Join(t.TempDir(), "committed")
	require.NoError(t, st.ds.mobility.Checkpoints.Restore(context.Background(), ref, dst))
	data, err := os.ReadFile(filepath.Join(dst, "kept.txt"))
	require.NoError(t, err)
	assert.Equal(t, "original", string(data), "the linked artifact holds the process's real bytes")
	assert.NoFileExists(t, filepath.Join(dst, "partial.txt"))
	st.release(t, "publication")
	p3RequireCompleted(t, st.ds, id, 30*time.Second)
}

func TestPhase3E2E_InvalidExecutorOutputPreservesPriorWorkspace(t *testing.T) {
	st := bootP3Stack(t, map[string]p3Workflow{"p3-publication": {manifest: p3PublicationManifest}}, "")
	t.Cleanup(func() { st.release(t, "publication") })
	id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-publication", map[string]any{"gateDir": st.gateDir}, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	p3AwaitPublication(t, st, id)

	// Check the execution directory as well as the immutable recovery artifact:
	// pointer-only assertions would miss an omitted completion releaser.
	workDir := filepath.Join(st.workspaceDir, "instances", id.String())
	data, err := os.ReadFile(filepath.Join(workDir, "kept.txt"))
	require.NoError(t, err)
	assert.Equal(t, "original", string(data), "executor rejection rolls back the actual workspace before routing")
	assert.NoFileExists(t, filepath.Join(workDir, "partial.txt"))
	execErrors := rrStrings(t, st.ds, `SELECT json_extract(error, '$.error') FROM node_executions WHERE instance_id = ? AND node_id = 'invalid'`, id.String())
	require.Len(t, execErrors, 1)
	assert.Contains(t, execErrors[0], "stdout is not valid JSON")
	assert.Equal(t, []string{"failed"}, rrStrings(t, st.ds, `SELECT state FROM runner_jobs WHERE run_id = ? AND node_id = 'invalid'`, id.String()))
	assert.Empty(t, rrStrings(t, st.ds, `SELECT s.invocation_id FROM step_commits s WHERE s.run_id = ? AND s.node_id = 'invalid'`, id.String()), "invalid output cannot commit a successful continuation")
	assert.Empty(t, rrStrings(t, st.ds, `SELECT c.job_id FROM workspace_checkpoints c JOIN runner_jobs j ON j.id = c.job_id WHERE j.run_id = ? AND j.node_id = 'invalid' AND c.state = 'committed'`, id.String()))
	var state, base, hash string
	var version int64
	require.NoError(t, st.ds.db.QueryRow(`SELECT c.state, c.base_ref, c.version, c.manifest_hash
		FROM workspace_checkpoints c JOIN runner_jobs j ON j.id = c.job_id
		WHERE j.run_id = ? AND j.node_id = 'invalid'`, id.String()).Scan(&state, &base, &version, &hash))
	assert.Equal(t, "prepared", state, "real candidate preparation precedes executor JSON validation")
	latest, ok, err := st.ds.mobility.Checkpoints.Latest(context.Background(), id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, latest.String(), base, "the rejected candidate never replaces its committed base")
	assert.Greater(t, version, latest.Version)
	assert.NotEqual(t, latest.ManifestHash, hash)
	dst := filepath.Join(t.TempDir(), "recovery")
	require.NoError(t, st.ds.mobility.Checkpoints.Restore(context.Background(), latest, dst))
	committed, err := os.ReadFile(filepath.Join(dst, "kept.txt"))
	require.NoError(t, err)
	assert.Equal(t, "original", string(committed))
	assert.NoFileExists(t, filepath.Join(dst, "partial.txt"))
	assert.Equal(t, []string{"0"}, rrStrings(t, st.ds, `SELECT CAST(dirty AS TEXT) FROM workspace_homes WHERE run_id = ?`, id.String()))
	assert.Empty(t, rrStrings(t, st.ds, `SELECT resource_key FROM workspace_leases WHERE resource_key = ? AND active = 1`, "run:"+id.String()))
	st.release(t, "publication")
	p3RequireCompleted(t, st.ds, id, 30*time.Second)
}
