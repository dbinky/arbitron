package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/arbitron/arbitron/domain/runneragent"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The native harness fails once, then holds its second invocation across the
// restart. Neither the journal nor the attempt-2 assignment is seeded by SQL.
func TestPhase3E2E_RestartAdoptsSecondWorkflowAttempt(t *testing.T) {
	manifest := strings.Replace(p3AdoptManifest, `"id": "hold",`,
		`"id": "hold", "errorBehavior": {"type":"retry","retries":1,"retryDelaySeconds":1},`, 1)
	st := bootP3Stack(t, map[string]p3Workflow{"p3-adopt": {manifest: manifest, files: p3Files(nil)}}, "")
	script, err := os.ReadFile(st.runnerClaude)
	require.NoError(t, err)
	script = []byte(strings.Replace(string(script), "  P3-HOLD)\n", `  P3-HOLD)
    if [ ! -f "$gate/retry.failed" ]; then
      touch "$gate/retry.failed"
      echo 'transient native execution failure' >&2
      exit 17
    fi
`, 1))
	require.NoError(t, os.WriteFile(st.runnerClaude, script, 0o700))
	mac := startWorkspaceRunner(t, st, "retry-mac", runneragent.OpAgent)
	id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-adopt", nil, "normal")
	require.NoError(t, err)
	t.Cleanup(func() {
		st.release(t, "hold")
		_ = st.ds.eng.Cancel(adminCtxForLocalUser(t, st.ds), id)
	})
	st.awaitFile(t, "hold.started", 30*time.Second)

	inv := p3RetryInvocation(t, st, id)
	progress, err := st.ds.mobility.Commits.LoadRetryProgress(context.Background(), inv)
	require.NoError(t, err)
	assert.Equal(t, 2, progress.Attempt, "the real first failure must feed the durable journal")
	assert.NotNil(t, progress.RetryNotBefore)
	assert.False(t, progress.Exhausted)
	jobs, err := st.ds.runners.ledger.ListByRun(context.Background(), id)
	require.NoError(t, err)
	require.Len(t, jobs, 2)
	var live runner.Job
	for _, j := range jobs {
		if j.Key.Attempt == 2 {
			live = j
		}
	}
	require.Equal(t, runner.JobRunning, live.State)
	require.Equal(t, inv, live.Key.InvocationID)
	if progress.RetryNotBefore != nil {
		assert.False(t, live.CreatedAt.Before(*progress.RetryNotBefore), "the retry delay precedes the actual second assignment")
	}

	mac.conn.cut()
	st.crashAndRestart(t)
	p3CancelRetryOnCleanup(t, st, id)
	mac.conn.allow()
	st.release(t, "hold")
	assert.Eventually(t, func() bool {
		i, err := st.ds.instanceRepo.Get(context.Background(), id)
		return err == nil && i.State == instance.StateCompleted
	}, 60*time.Second, 50*time.Millisecond, "the adopted retry must commit and complete")

	assert.Equal(t, 2, st.tagCount(t, "P3-HOLD"), "SINK: attempt 1 runs once; the live attempt 2 is adopted, not relaunched")
	assert.Equal(t, []string{"1:failed", "2:completed"}, rrStrings(t, st.ds,
		`SELECT attempt || ':' || state FROM runner_jobs WHERE run_id = ? ORDER BY attempt`, id.String()))
	assert.Equal(t, []string{live.ID.String()}, rrStrings(t, st.ds,
		`SELECT id FROM runner_jobs WHERE run_id = ? AND state = 'completed'`, id.String()))
	assert.Equal(t, []string{"1:failed", "2:succeeded"}, rrStrings(t, st.ds,
		`SELECT attempt || ':' || status FROM node_executions WHERE instance_id = ? ORDER BY attempt`, id.String()))
	assert.NotEmpty(t, rrStrings(t, st.ds, `SELECT kind FROM pool_events WHERE run_id = ? AND json_extract(detail, '$.jobId') = ? AND kind = ?`, id.String(), live.ID.String(), runner.EventJobAdopted))
	assert.Contains(t, p3Output(t, st.ds, id, "hold"), "step2,|")
}

const p3RetryExhaustedManifest = `{
  "name":"p3-retry-exhausted", "description":"native failures exhaust one durable retry", "inputs":[],
  "nodes":[{"id":"fail","type":"tool_call","entrypoint":true,
    "errorBehavior":{"type":"retry","retries":1},
    "config":{"command":"sh","args":["-c","echo run >> \"$1\"; exit 17","sh","{{counter}}"]}}],
  "edges":[]
}`

func TestPhase3E2E_RestartKeepsExhaustedRetryBudget(t *testing.T) {
	st := bootP3Stack(t, map[string]p3Workflow{"p3-retry-exhausted": {manifest: p3RetryExhaustedManifest}}, "")
	// Model a crash after journaling the terminal failure but before the run
	// state changes. The trigger does not manufacture any retry progress.
	_, err := st.ds.db.Exec(`CREATE TRIGGER p3_retry_hold_terminal BEFORE UPDATE OF state ON instances
		WHEN OLD.workflow_name = 'p3-retry-exhausted' AND OLD.state = 'running' AND NEW.state != 'running'
		BEGIN SELECT RAISE(ABORT, 'crash before failed state'); END`)
	require.NoError(t, err)
	counter := filepath.Join(t.TempDir(), "counter")
	id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-retry-exhausted", map[string]any{"counter": counter}, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return nodeExecutionCount(t, st.ds, id, "fail") == 2 },
		30*time.Second, 20*time.Millisecond)
	st.ds.queueMgr.Stop()
	st.ds.eng.Shutdown()
	inv := p3RetryInvocation(t, st, id)
	progress, err := st.ds.mobility.Commits.LoadRetryProgress(context.Background(), inv)
	require.NoError(t, err)
	assert.True(t, progress.Exhausted, "the real exhausting failure must be durable before restart")
	assert.Equal(t, 2, progress.Attempt)
	require.Equal(t, 2, p3CountLines(t, counter))
	_, err = st.ds.db.Exec(`DROP TRIGGER p3_retry_hold_terminal`)
	require.NoError(t, err)
	st.crashAndRestart(t)
	p3CancelRetryOnCleanup(t, st, id)

	require.Eventually(t, func() bool {
		i, err := st.ds.instanceRepo.Get(context.Background(), id)
		return err == nil && i.State == instance.StateFailed
	}, 30*time.Second, 20*time.Millisecond)
	i, err := st.ds.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	require.NotNil(t, i.FailedNodeID)
	assert.Equal(t, "fail", *i.FailedNodeID)
	assert.Equal(t, 2, p3CountLines(t, counter), "SINK: an exhausted retry budget must never launch another native command")
	assert.Equal(t, []string{"1:failed", "2:failed"}, rrStrings(t, st.ds,
		`SELECT attempt || ':' || status FROM node_executions WHERE instance_id = ? ORDER BY attempt`, id.String()))
	assert.Len(t, rrStrings(t, st.ds, `SELECT id FROM runner_jobs WHERE run_id = ?`, id.String()), 2, "replaying exhaustion creates no assignment")
}

// The restart happens while the retry is sleeping, not just after attempt 2
// started. Its assignment must honor the original absolute deadline.
func TestPhase3E2E_RestartPreservesRemainingRetryDelay(t *testing.T) {
	manifest := strings.Replace(p3RetryExhaustedManifest, `"retries":1`, `"retries":1,"retryDelaySeconds":15`, 1)
	manifest = strings.Replace(manifest, `echo run >> \"$1\"; exit 17`,
		`echo run >> \"$1\"; if [ ! -f \"$1.failed\" ]; then touch \"$1.failed\"; exit 17; fi; echo '{}'`, 1)
	st := bootP3Stack(t, map[string]p3Workflow{"p3-retry-exhausted": {manifest: manifest}}, "")
	counter := filepath.Join(t.TempDir(), "counter")
	id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-retry-exhausted", map[string]any{"counter": counter}, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return nodeExecutionCount(t, st.ds, id, "fail") == 1 },
		30*time.Second, 20*time.Millisecond)
	progress, err := st.ds.mobility.Commits.LoadRetryProgress(context.Background(), p3RetryInvocation(t, st, id))
	require.NoError(t, err)
	require.Equal(t, 2, progress.Attempt)
	require.NotNil(t, progress.RetryNotBefore)
	// Do not gracefully join the sleeping execution: a crash leaves its
	// timer behind while the new server reopens the durable journal.
	st.crashAndRestart(t)
	p3CancelRetryOnCleanup(t, st, id)
	require.True(t, time.Now().Before(*progress.RetryNotBefore), "the new server must boot while some retry delay remains")
	p3RequireCompleted(t, st.ds, id, 30*time.Second)
	jobs, err := st.ds.runners.ledger.ListByRun(context.Background(), id)
	require.NoError(t, err)
	require.Len(t, jobs, 2)
	var second runner.Job
	for _, j := range jobs {
		if j.Key.Attempt == 2 {
			second = j
		}
	}
	require.Equal(t, runner.JobCompleted, second.State)
	assert.False(t, second.CreatedAt.Before(*progress.RetryNotBefore), "SINK: no native assignment before the persisted deadline")
	assert.Equal(t, 2, p3CountLines(t, counter), "SINK: the failed first attempt is not executed again")
	assert.Equal(t, []string{"1:failed", "2:succeeded"}, rrStrings(t, st.ds,
		`SELECT attempt || ':' || status FROM node_executions WHERE instance_id = ? ORDER BY attempt`, id.String()))
}

// Register after each boot so even a failed sink assertion cancels the run
// before that server's Close joins its engine goroutines.
func p3CancelRetryOnCleanup(t *testing.T, st *p3Stack, id uuid.UUID) {
	t.Helper()
	t.Cleanup(func() { _ = st.ds.eng.Cancel(adminCtxForLocalUser(t, st.ds), id) })
}

func p3RetryInvocation(t *testing.T, st *p3Stack, id uuid.UUID) uuid.UUID {
	t.Helper()
	var raw string
	require.NoError(t, st.ds.db.QueryRow(`SELECT id FROM node_invocations WHERE run_id = ? AND committed_at IS NULL`, id.String()).Scan(&raw))
	inv, err := uuid.Parse(raw)
	require.NoError(t, err)
	return inv
}
