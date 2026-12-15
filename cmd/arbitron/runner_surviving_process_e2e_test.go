package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/runner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Both the shell and its descendant ignore TERM. The descendant writes real
// workspace bytes until recovery confirms that the entire old group is gone.
const p3SurvivingWriterScript = `gate="$1"
echo attempt >> "$gate/attempts"
if mkdir "$gate/first" 2>/dev/null; then
  trap '' TERM
  (trap '' TERM; while [ ! -f "$gate/emergency.release" ]; do printf dirty > owner.txt; echo tick >> "$gate/ticks"; sleep .05; done) &
  echo $! > "$gate/child.pid"
  while [ ! -s "$gate/ticks" ]; do sleep .05; done
  touch "$gate/survivor.reached"
  wait
else
  child=$(cat "$gate/child.pid")
  if kill -0 "$child" 2>/dev/null; then echo alive > "$gate/repeat.child"; else echo gone > "$gate/repeat.child"; fi
  cat owner.txt > "$gate/repeat.base"
  touch "$gate/repeat.reached"
  while [ ! -f "$gate/repeat.release" ]; do sleep .05; done
  printf recovered > owner.txt
  printf '{}'
fi`

// This is a regression guard for the existing supervised-launch/recovery root,
// not a synthetic process-store fixture or a fake stop acknowledgement.
func TestPhase3E2E_SurvivingProcessStopsBeforeRestore(t *testing.T) {
	manifest := fmt.Sprintf(`{
  "name":"p3-survivor", "description":"stop the old writer before restoring its base", "inputs":[],
  "nodes":[
    {"id":"seed","type":"tool_call","entrypoint":true,"config":{"portable":true,"command":"sh","args":["-c","printf committed-base > owner.txt; printf '{}'"]}},
    {"id":"writer","type":"tool_call","config":{"portable":true,"command":"sh","args":["-c",%s,"sh","{{gateDir}}"]}},
    {"id":"tail","type":"tool_call","config":{"command":"sh","args":["-c","touch \"$1/tail.reached\"; while [ ! -f \"$1/tail.release\" ]; do sleep .05; done; printf '{}'","sh","{{gateDir}}"]}}
  ],
  "edges":[{"source":"seed","target":"writer"},{"source":"writer","target":"tail"}]
}`, strconv.Quote(p3SurvivingWriterScript))
	st := bootP3Stack(t, map[string]p3Workflow{"p3-survivor": {manifest: manifest}}, "")
	t.Cleanup(func() { st.release(t, "emergency"); st.release(t, "repeat"); st.release(t, "tail") })
	ctx := adminCtxForLocalUser(t, st.ds)
	id, _, err := st.ds.eng.Trigger(ctx, "p3-survivor", map[string]any{"gateDir": st.gateDir}, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	require.Eventually(t, func() bool {
		if _, err := os.Stat(filepath.Join(st.gateDir, "survivor.reached")); err == nil {
			return true
		}
		inst, err := st.ds.instanceRepo.Get(ctx, id)
		return err == nil && inst.State.IsTerminal()
	}, 30*time.Second, 20*time.Millisecond, "the first launch must reach a durable outcome")

	jobs, err := st.ds.runners.ledger.ListByRun(ctx, id)
	require.NoError(t, err)
	var writer runner.Job
	for _, j := range jobs {
		if j.NodeID == "writer" {
			writer = j
		}
	}
	var guardian int
	var marker, state string
	require.NoError(t, st.ds.db.QueryRow(`SELECT guardian_pid, process_start_marker, state FROM builtin_processes
		WHERE job_id = ? AND generation = ?`, writer.ID.String(), writer.Generation).Scan(&guardian, &marker, &state))
	require.Equal(t, runner.BuiltInRunnerID, writer.RunnerID)
	require.Equal(t, runner.JobRunning, writer.State)
	require.Greater(t, guardian, 1, "the real assignment must feed the supervised launch")
	require.NotEmpty(t, marker)
	require.Equal(t, "running", state)
	childBytes, err := os.ReadFile(filepath.Join(st.gateDir, "child.pid"))
	require.NoError(t, err)
	child, err := strconv.Atoi(strings.TrimSpace(string(childBytes)))
	require.NoError(t, err)
	require.Greater(t, child, 1)
	// Never signal ids after a confirmed stop: they could have been reused.
	t.Cleanup(func() {
		var stopped string
		if err := st.ds.db.QueryRow(`SELECT state FROM builtin_processes WHERE job_id = ? AND generation = ?`,
			writer.ID.String(), writer.Generation).Scan(&stopped); err == nil && stopped != "stopped" {
			_ = syscall.Kill(-guardian, syscall.SIGKILL)
		}
	})
	require.NoError(t, syscall.Kill(child, 0), "the descendant really survives before the crash")
	workDir := filepath.Join(st.workspaceDir, "instances", id.String())
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(filepath.Join(workDir, "owner.txt"))
		return err == nil && string(data) == "dirty"
	}, time.Second, 10*time.Millisecond, "the surviving descendant must really dirty the workspace")
	base, ok, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	claim, held, err := st.ds.mobility.Leases.Active(ctx, "run:"+id.String())
	require.NoError(t, err)
	require.True(t, held)
	require.Equal(t, runner.JobHolder(writer), claim.Holder)
	// Snapshot the exact stop/fence facts when recovery takes the writer's
	// resource, BEFORE RestoreBuiltIn can run. A later stop is not sufficient.
	_, err = st.ds.db.Exec(fmt.Sprintf(`CREATE TABLE survivor_takeover (process_state TEXT, ledger_generation INTEGER);
		CREATE TRIGGER survivor_takeover_snapshot AFTER INSERT ON workspace_lease_supersessions
		WHEN NEW.resource_key = 'run:%s' AND NEW.old_token = '%s'
		BEGIN
		  INSERT INTO survivor_takeover SELECT p.state, j.generation FROM builtin_processes p
		  JOIN runner_jobs j ON j.id = p.job_id WHERE p.job_id = '%s' AND p.generation = %d;
		END`, id, claim.Fence.Token, writer.ID, writer.Generation))
	require.NoError(t, err)

	// No graceful shutdown or manual stop: startup must discover the persisted
	// job/process/claim, fence it, confirm death, restore, and only then repeat.
	old := st.ds
	require.NoError(t, old.db.Close())
	// A crashed process's owner lock dies with it; release it as main's crash
	// simulations do, so the restarted process can open the database.
	if old.ownerLock != nil {
		require.NoError(t, old.ownerLock.Release())
	}
	restarted, restartErr := initStartedDomain(context.Background(), st.configPath)
	// Register after startup so even a refused recovery can release the old
	// TERM-ignoring fixture before the abandoned engine is joined.
	t.Cleanup(func() {
		st.release(t, "emergency")
		st.release(t, "repeat")
		st.release(t, "tail")
		old.queueMgr.Stop()
		old.eng.Shutdown()
	})
	require.NoError(t, restartErr)
	t.Cleanup(func() { restarted.Close(context.Background()) })
	st.serve(restarted)
	p3CancelRetryOnCleanup(t, st, id)
	st.awaitFile(t, "repeat.reached", 30*time.Second)
	ctx = context.Background()
	data, err := os.ReadFile(filepath.Join(st.gateDir, "repeat.child"))
	require.NoError(t, err)
	assert.Equal(t, "gone\n", string(data), "SINK: the replacement observed no surviving old descendant")
	data, err = os.ReadFile(filepath.Join(st.gateDir, "repeat.base"))
	require.NoError(t, err)
	assert.Equal(t, "committed-base", string(data), "SINK: repeat starts from the committed checkpoint, not interrupted writes")
	assert.ErrorIs(t, syscall.Kill(child, 0), syscall.ESRCH)
	assert.ErrorIs(t, syscall.Kill(-guardian, 0), syscall.ESRCH, "the whole old process group is gone")
	require.NoError(t, st.ds.db.QueryRow(`SELECT state FROM builtin_processes WHERE job_id = ? AND generation = ?`,
		writer.ID.String(), writer.Generation).Scan(&state))
	assert.Equal(t, "stopped", state, "SINK: durable stop evidence belongs to the actual old assignment")
	var takeoverState string
	var fencedGeneration int64
	require.NoError(t, st.ds.db.QueryRow(`SELECT process_state, ledger_generation FROM survivor_takeover`).Scan(&takeoverState, &fencedGeneration))
	assert.Equal(t, "stopped", takeoverState, "SINK: stop confirmation preceded resource takeover and restore")
	assert.Greater(t, fencedGeneration, writer.Generation, "the old launch was fenced before restoring")
	ticks, err := os.ReadFile(filepath.Join(st.gateDir, "ticks"))
	require.NoError(t, err)
	assert.Equal(t, 2, p3CountLines(t, filepath.Join(st.gateDir, "attempts")))
	latest, ok, err := st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, base, latest, "the interrupted operation did not publish its dirty bytes")
	replacement, held, err := st.ds.mobility.Leases.Active(ctx, claim.Fence.Key)
	require.NoError(t, err)
	require.True(t, held)
	assert.NotEqual(t, claim.Fence.Token, replacement.Fence.Token)
	assert.Greater(t, replacement.Fence.Generation, claim.Fence.Generation)

	st.release(t, "repeat")
	st.awaitFile(t, "tail.reached", 30*time.Second)
	latest, ok, err = st.ds.mobility.Checkpoints.Latest(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Greater(t, latest.Version, base.Version)
	dst := filepath.Join(t.TempDir(), "restored")
	require.NoError(t, st.ds.mobility.Checkpoints.Restore(ctx, latest, dst))
	data, err = os.ReadFile(filepath.Join(dst, "owner.txt"))
	require.NoError(t, err)
	assert.Equal(t, "recovered", string(data), "SINK: only the replacement writer's validated bytes commit")
	assert.Len(t, rrStrings(t, st.ds, `SELECT o.job_id FROM step_commit_operations o JOIN runner_jobs j ON j.id = o.job_id
		AND j.generation = o.job_generation WHERE j.run_id = ? AND j.node_id = 'writer' AND j.state = 'completed'
		AND o.resource_token = ? AND o.resource_generation = ? AND o.checkpoint_ref = ?`,
		id.String(), replacement.Fence.Token.String(), replacement.Fence.Generation, latest.String()), 1)
	assert.Len(t, p3CompletedOn(t, st.ds, id, "seed"), 1, "the already-committed process did not repeat")
	afterTicks, err := os.ReadFile(filepath.Join(st.gateDir, "ticks"))
	require.NoError(t, err)
	assert.Equal(t, ticks, afterTicks, "the old descendant cannot write after restore or publication")
	assert.Positive(t, p3NoticeCount(t, st.ds, id, "writer"))
	_, held, err = st.ds.mobility.Leases.Active(ctx, claim.Fence.Key)
	require.NoError(t, err)
	assert.False(t, held, "the replacement's validated commit releases its exact writer claim")
	st.release(t, "tail")
	p3RequireCompleted(t, st.ds, id, 30*time.Second)
}
