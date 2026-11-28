package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const p3WriterManifest = `{
  "name": "p3-writer",
  "description": "hold a real workspace writer with another slot available",
  "inputs": [],
  "nodes": [
    {"id": "writer", "type": "tool_call", "entrypoint": true,
     "config": {"portable": true, "command": "sh", "args": ["-c", "printf in-flight > owner.txt; touch \"$1/writer.reached\"; while [ ! -f \"$1/writer.release\" ]; do sleep .05; done; printf committed > owner.txt; printf '{}'", "sh", "{{gateDir}}"]}},
    {"id": "tail", "type": "tool_call",
     "config": {"command": "sh", "args": ["-c", "touch \"$1/tail.reached\"; while [ ! -f \"$1/tail.release\" ]; do sleep .05; done; printf '{}'", "sh", "{{gateDir}}"]}}
  ],
  "edges": [{"source": "writer", "target": "tail"}]
}`

// Regression acceptance for design Phase 3 §2: a second slot on the SAME
// runner is not permission to mutate an already-held run workspace. The first
// request comes from the real workflow executor; the contender enters through
// the root's routed process port with that live invocation's identity.
func TestPhase3E2E_TwoSameRunnerWritersCannotOverlap(t *testing.T) {
	st := bootP3Stack(t, map[string]p3Workflow{"p3-writer": {manifest: p3WriterManifest}}, "")
	ctx := adminCtxForLocalUser(t, st.ds)
	limit := 2
	_, err := st.ds.runners.service.Update(ctx, runner.BuiltInRunnerID, runner.RunnerConfigPatch{StepLimit: &limit})
	require.NoError(t, err)
	t.Cleanup(func() {
		st.release(t, "writer")
		st.release(t, "tail")
	})
	id, _, err := st.ds.eng.Trigger(ctx, "p3-writer", map[string]any{"gateDir": st.gateDir}, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	st.awaitFile(t, "writer.reached", 30*time.Second)

	jobs, err := st.ds.runners.ledger.ListByRun(ctx, id)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	first := jobs[0]
	require.Equal(t, runner.BuiltInRunnerID, first.RunnerID)
	claim, held, err := st.ds.mobility.Leases.Active(ctx, "run:"+id.String())
	require.NoError(t, err)
	require.True(t, held, "the actual process must hold the root's durable lease")
	require.Equal(t, runner.JobHolder(first), claim.Holder)
	base, ok, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)

	workDir := filepath.Join(st.workspaceDir, "instances", id.String())
	contenderCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	sink := engine.NewStepCompletionSink()
	contenderCtx = engine.ContextWithStepCompletionSink(engine.ContextWithStepIdentity(contenderCtx, engine.StepIdentity{
		RunID: id, NodeID: first.NodeID, InvocationID: first.Key.InvocationID,
		OperationID: "contending-writer", Kind: engine.OperationNode, Attempt: first.Key.Attempt,
	}), sink)
	_, err = st.ds.runners.process.RunProcess(contenderCtx, engine.ProcessSpec{
		Kind: engine.ProcessToolCall, Portable: true, Command: "sh", WorkDir: workDir,
		Args: []string{"-c", "printf intruder > intruder.txt; printf overwritten > owner.txt; printf '{}'"},
	})
	require.ErrorIs(t, err, runner.ErrResourceBusy, "refusal must be the writer fence, not a full runner or missing completion sink")
	assert.Empty(t, sink.Completions())
	data, err := os.ReadFile(filepath.Join(workDir, "owner.txt"))
	require.NoError(t, err)
	assert.Equal(t, "in-flight", string(data), "a refused attempt must neither execute nor roll back the live writer")
	assert.NoFileExists(t, filepath.Join(workDir, "intruder.txt"))
	after, held, err := st.ds.mobility.Leases.Active(ctx, claim.Fence.Key)
	require.NoError(t, err)
	require.True(t, held)
	assert.Equal(t, claim, after, "refusing another writer must preserve the exact token/holder")
	latest, ok, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, base, latest)

	var contenderID string
	require.NoError(t, st.ds.db.QueryRow(`SELECT id FROM runner_jobs WHERE run_id = ? AND operation_id = 'contending-writer'
		AND runner_id = 'builtin' AND state = 'failed'`, id.String()).Scan(&contenderID))
	assert.NotEqual(t, first.ID.String(), contenderID, "two distinct jobs really reserved the same runner")
	assert.Empty(t, rrStrings(t, st.ds, `SELECT job_id FROM builtin_processes WHERE job_id = ?`, contenderID), "the contender never launches")
	assert.Empty(t, rrStrings(t, st.ds, `SELECT job_id FROM workspace_checkpoints WHERE job_id = ?`, contenderID), "the contender publishes nothing")

	st.release(t, "writer")
	st.awaitFile(t, "tail.reached", 30*time.Second)
	var refString string
	require.NoError(t, st.ds.db.QueryRow(`SELECT o.checkpoint_ref FROM step_commit_operations o
		JOIN runner_jobs j ON j.id = o.job_id WHERE j.id = ? AND j.state = 'completed'
		AND o.resource_token = ? AND o.resource_generation = ?`, first.ID.String(), claim.Fence.Token.String(), claim.Fence.Generation).Scan(&refString))
	ref, err := runner.ParseCheckpointRef(refString)
	require.NoError(t, err)
	require.Greater(t, ref.Version, base.Version)
	require.Equal(t, id, ref.RunID)
	dst := filepath.Join(t.TempDir(), "committed")
	require.NoError(t, st.ds.mobility.Checkpoints.Restore(ctx, ref, dst))
	data, err = os.ReadFile(filepath.Join(dst, "owner.txt"))
	require.NoError(t, err)
	assert.Equal(t, "committed", string(data), "the original writer still commits its own bytes under its original claim")
	assert.NoFileExists(t, filepath.Join(dst, "intruder.txt"))
	_, held, err = st.ds.mobility.Leases.Active(ctx, claim.Fence.Key)
	require.NoError(t, err)
	assert.False(t, held, "the validated commit releases the writer lease")
	st.release(t, "tail")
	p3RequireCompleted(t, st.ds, id, 30*time.Second)
}
