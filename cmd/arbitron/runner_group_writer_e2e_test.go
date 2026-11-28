package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const p3GroupWriterManifest = `{
  "name": "p3-group-writer",
  "description": "group snapshot contends with a live routed workspace writer",
  "inputs": [],
  "nodes": [
    {"id": "seed", "type": "tool_call", "entrypoint": true,
     "config": {"portable": true, "command": "sh", "args": ["-c", "printf committed > owner.txt; printf '{}' "]}},
    {"id": "wait", "type": "spawn_workflow",
     "config": {"childWorkflow": "p3-gate-child", "spawnMode": "wait_for_child", "inputs": {"gateDir": "{{gateDir}}"}}},
    {"id": "g", "type": "parallel_group",
     "config": {"group": {"form": "branches", "tasks": [{"key": "a", "entry": "branch"}],
       "completionRule": "all_succeed", "unfinishedBehavior": "cancel_unfinished", "gatherMode": "results_and_files",
       "resolverProfile": "default-agent"}}},
    {"id": "branch", "type": "tool_call",
     "config": {"command": "sh", "args": ["-c", "printf '{\"owner\":\"%s\"}' \"$(cat owner.txt)\""]}},
    {"id": "done", "type": "transform",
     "config": {"operations": [{"variable": "finished", "operation": "set", "value": true}]}}
  ],
  "edges": [
    {"source": "seed", "target": "wait"},
    {"source": "wait", "target": "g", "output": "success"},
    {"source": "wait", "target": "done", "output": "failure"},
    {"source": "g", "target": "branch", "output": "task", "label": "a"},
    {"source": "g", "target": "done", "output": "success"},
    {"source": "g", "target": "done", "output": "failure"}
  ]
}`

// The group launcher and the routed process port both come from the real root.
// A child gate positions the parent before its group snapshot without holding
// the parent's workspace. The contender uses that parent's live invocation.
func TestPhase3E2E_GroupMutationAndStepShareOneLease(t *testing.T) {
	requireHostGit(t)
	st := bootP3Stack(t, map[string]p3Workflow{
		"p3-group-writer": {manifest: p3GroupWriterManifest},
		"p3-gate-child":   {manifest: p3GateChildManifest},
	}, "")
	ctx := adminCtxForLocalUser(t, st.ds)
	limit := 2 // child gate and parent writer must have capacity simultaneously
	_, err := st.ds.runners.service.Update(ctx, runner.BuiltInRunnerID, runner.RunnerConfigPatch{StepLimit: &limit})
	require.NoError(t, err)
	t.Cleanup(func() {
		st.release(t, "child")
		st.release(t, "group-writer")
	})
	id, _, err := st.ds.eng.Trigger(ctx, "p3-group-writer", map[string]any{"gateDir": st.gateDir}, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	st.awaitFile(t, "child.reached", 30*time.Second)
	require.Eventually(t, func() bool {
		i, err := st.ds.instanceRepo.Get(ctx, id)
		return err == nil && i.State == instance.StateWaiting
	}, 10*time.Second, 20*time.Millisecond)
	inv, err := st.ds.invocations.Begin(ctx, id, "wait")
	require.NoError(t, err)
	base, ok, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	workDir := filepath.Join(st.workspaceDir, "instances", id.String())

	// Prove the reverse direction too: the root's group resource holds a
	// durable claim with no active parent job for a ledger-only guard to see.
	groupClaim, err := st.ds.mobility.Resource.Acquire(ctx, id, workDir, "group snapshot")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, st.ds.mobility.Resource.Release(context.Background(), groupClaim)) })
	groupRecord, held, err := st.ds.mobility.Leases.Active(ctx, groupClaim.Key)
	require.NoError(t, err)
	require.True(t, held)
	require.Equal(t, groupClaim, groupRecord.Fence)
	require.Equal(t, runner.GroupHolder(id, "group snapshot"), groupRecord.Holder)
	blockedSink := engine.NewStepCompletionSink()
	t.Cleanup(func() {
		assert.NoError(t, st.ds.runners.dispatcher.ReleaseCompletions(context.Background(), blockedSink.Completions(), errors.New("discard refused writer")))
	})
	blockedCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	blockedCtx = engine.ContextWithStepCompletionSink(engine.ContextWithStepIdentity(blockedCtx, engine.StepIdentity{
		RunID: id, NodeID: "wait", InvocationID: inv.ID,
		OperationID: "blocked-by-group", Kind: engine.OperationNode, Attempt: 1,
	}), blockedSink)
	_, err = st.ds.runners.process.RunProcess(blockedCtx, engine.ProcessSpec{
		Kind: engine.ProcessToolCall, Portable: true, Command: "sh", WorkDir: workDir, Dir: workDir,
		Args: []string{"-c", "printf forbidden > forbidden.txt; printf '{}'"},
	})
	assert.ErrorIs(t, err, runner.ErrResourceBusy, "a real group claim must fence a step even with spare runner capacity")
	assert.Empty(t, blockedSink.Completions())
	assert.NoFileExists(t, filepath.Join(workDir, "forbidden.txt"))
	var blockedID string
	require.NoError(t, st.ds.db.QueryRow(`SELECT id FROM runner_jobs WHERE run_id = ?
		AND operation_id = 'blocked-by-group' AND state = 'failed' AND runner_id = 'builtin'`, id.String()).Scan(&blockedID))
	assert.Empty(t, rrStrings(t, st.ds, `SELECT job_id FROM builtin_processes WHERE job_id = ?`, blockedID))
	assert.Empty(t, rrStrings(t, st.ds, `SELECT job_id FROM workspace_checkpoints WHERE job_id = ?`, blockedID))
	afterGroup, held, err := st.ds.mobility.Leases.Active(ctx, groupClaim.Key)
	require.NoError(t, err)
	require.True(t, held)
	assert.Equal(t, groupRecord, afterGroup, "the refused step must not release or replace the group's exact claim")
	require.NoError(t, st.ds.mobility.Resource.Release(ctx, groupClaim))

	sink := engine.NewStepCompletionSink()
	writerCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	writerCtx = engine.ContextWithStepCompletionSink(engine.ContextWithStepIdentity(writerCtx, engine.StepIdentity{
		RunID: id, NodeID: "wait", InvocationID: inv.ID,
		OperationID: "concurrent-workspace-writer", Kind: engine.OperationNode, Attempt: 1,
	}), sink)
	finished := make(chan struct{})
	var writerErr error
	released := false
	go func() {
		defer close(finished)
		_, writerErr = st.ds.runners.process.RunProcess(writerCtx, engine.ProcessSpec{
			Kind: engine.ProcessToolCall, Portable: true, Command: "sh", WorkDir: workDir, Dir: workDir,
			Args: []string{"-c", `printf in-flight > owner.txt; printf private > partial.txt; touch "$1/group-writer.reached"; while [ ! -f "$1/group-writer.release" ]; do sleep .05; done; printf '{}'`, "sh", st.gateDir},
		})
	}()
	// Join and release real receipts even if a later assertion fails, before
	// the stack closes its DB or attempts to stop the held subprocess.
	t.Cleanup(func() {
		st.release(t, "group-writer")
		cancel()
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			t.Error("routed writer did not stop")
		}
		if !released {
			assert.NoError(t, st.ds.runners.dispatcher.ReleaseCompletions(context.Background(), sink.Completions(), errors.New("discard uncommitted concurrent writer")))
		}
	})
	st.awaitFile(t, "group-writer.reached", 30*time.Second)
	claim, held, err := st.ds.mobility.Leases.Active(ctx, "run:"+id.String())
	require.NoError(t, err)
	require.True(t, held)
	var writerID string
	require.NoError(t, st.ds.db.QueryRow(`SELECT id FROM runner_jobs WHERE run_id = ?
		AND operation_id = 'concurrent-workspace-writer' AND state = 'running' AND runner_id = 'builtin'`, id.String()).Scan(&writerID))
	require.NotNil(t, claim.Job)
	require.Equal(t, writerID, claim.Job.JobID.String())
	job, err := st.ds.runners.ledger.Get(ctx, claim.Job.JobID)
	require.NoError(t, err)
	assert.Equal(t, runner.JobHolder(job), claim.Holder)
	assert.Equal(t, job.Fence(), *claim.Job)

	before, err := os.ReadFile(filepath.Join(workDir, "owner.txt"))
	require.NoError(t, err)
	require.Equal(t, "in-flight", string(before), "the process really edits the parent's directory before the group wakes")

	// This wakes the ACTUAL parallel_group executor and root-wired launcher.
	// It must refuse before a snapshot/roster can expose the in-flight files.
	st.release(t, "child")
	require.Eventually(t, func() bool {
		i, err := st.ds.instanceRepo.Get(ctx, id)
		if err != nil {
			return false
		}
		if i.State.IsTerminal() {
			return true
		}
		run, err := st.ds.groupRunRepo.GetByParentNode(ctx, id, "g")
		return err == nil && run != nil
	}, 30*time.Second, 20*time.Millisecond)
	parent, err := st.ds.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateFailed, parent.State)
	run, err := st.ds.groupRunRepo.GetByParentNode(ctx, id, "g")
	require.NoError(t, err)
	assert.Nil(t, run, "SINK: a busy parent must publish no snapshot, roster or child task")
	failures := rrStrings(t, st.ds, `SELECT json_extract(error, '$.error') FROM node_executions WHERE instance_id = ? AND node_id = 'g' AND status = 'failed'`, id.String())
	require.Len(t, failures, 1)
	assert.Contains(t, failures[0], engine.ErrWorkspaceBusy.Error())
	assert.Contains(t, failures[0], writerID, "the actual assigned writer, not an unrelated preparation failure, blocks the group")
	assert.Empty(t, rrStrings(t, st.ds, `SELECT t.child_instance_id FROM group_tasks t JOIN group_runs g ON g.id = t.group_run_id WHERE g.parent_instance_id = ?`, id.String()))
	still, held, err := st.ds.mobility.Leases.Active(ctx, claim.Fence.Key)
	require.NoError(t, err)
	require.True(t, held)
	assert.Equal(t, claim, still, "group refusal cannot release the running step's exact claim")
	data, err := os.ReadFile(filepath.Join(workDir, "owner.txt"))
	require.NoError(t, err)
	assert.Equal(t, "in-flight", string(data), "group refusal cannot restore over a live writer")
	data, err = os.ReadFile(filepath.Join(workDir, "partial.txt"))
	require.NoError(t, err)
	assert.Equal(t, "private", string(data))
	latest, ok, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, base, latest)

	st.release(t, "group-writer")
	select {
	case <-finished:
		require.NoError(t, writerErr)
	case <-time.After(10 * time.Second):
		t.Fatal("writer did not finish")
	}
	receipts := sink.Completions()
	require.Len(t, receipts, 1, "the real process produces its exact deferred completion")
	assert.Equal(t, engine.JobFenceRef{JobID: job.ID, RunnerID: string(job.RunnerID), Generation: job.Generation}, receipts[0].JobFence)
	require.NotNil(t, receipts[0].Workspace)
	assert.Equal(t, claim.Fence, receipts[0].Workspace.Resource)
	err = st.ds.runners.dispatcher.ReleaseCompletions(ctx, sink.Completions(), errors.New("parent failed before concurrent operation committed"))
	released = true
	require.NoError(t, err)
	_, held, err = st.ds.mobility.Leases.Active(ctx, claim.Fence.Key)
	require.NoError(t, err)
	assert.False(t, held)
	data, err = os.ReadFile(filepath.Join(workDir, "owner.txt"))
	require.NoError(t, err)
	assert.Equal(t, "committed", string(data), "only after the writer exits may cleanup restore the committed base")
	assert.NoFileExists(t, filepath.Join(workDir, "partial.txt"))
	assert.NoFileExists(t, filepath.Join(workDir, "forbidden.txt"))
	assert.Equal(t, []string{"failed"}, rrStrings(t, st.ds, `SELECT state FROM runner_jobs WHERE id = ?`, writerID))
	assert.Empty(t, rrStrings(t, st.ds, `SELECT job_id FROM step_commit_operations WHERE job_id = ?`, writerID))
	latest, ok, err = st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, base, latest, "discarding a writer cannot promote its prepared candidate")
}
