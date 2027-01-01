package main

import (
	"context"
	"fmt"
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

const retryAfterRestartManifest = `{
  "name": "retry-after-restart",
  "description": "one real script that fails once then succeeds",
  "inputs": [{"name": "counter", "type": "string", "required": true}],
  "nodes": [
    {"id": "work", "type": "script", "entrypoint": true,
     "config": {"scriptFile": "run.sh", "args": ["{{counter}}"]}}
  ],
  "edges": []
}`

const retryAfterRestartScript = `#!/bin/sh
counter="$1"
echo run >> "$counter"
if [ ! -f "$counter.failed" ]; then
  touch "$counter.failed"
  echo 'first native execution failed' >&2
  exit 17
fi
printf '{"ok":true,"output":"done"}\n'
`

// openInvocationFor returns the open visit of nodeID in runID from the real DB.
func openInvocationFor(t *testing.T, ds *domainStack, runID uuid.UUID, nodeID string) uuid.UUID {
	t.Helper()
	var raw string
	require.NoError(t, ds.db.QueryRow(
		`SELECT id FROM node_invocations WHERE run_id = ? AND node_id = ? AND committed_at IS NULL`,
		runID.String(), nodeID).Scan(&raw))
	id, err := uuid.Parse(raw)
	require.NoError(t, err)
	return id
}

func retryRootConfig(t *testing.T, root, workspaceDir string) string {
	t.Helper()
	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspaceDir) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n" +
		groupTestProfilesYAML
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	return configPath
}

func writeRetryAfterRestartWorkflow(t *testing.T, workspaceDir string) {
	t.Helper()
	writeWorkflow(t, workspaceDir, "retry-after-restart", retryAfterRestartManifest)
	dir := filepath.Join(workspaceDir, "users", localDefaultUser.String(), "retry-after-restart")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "run.sh"), []byte(retryAfterRestartScript), 0o700))
}

// TestRetryAfterRestartRerunsFailedNodeRoot drives the real composition root
// on two boots: a manually retried exhausted visit reruns its exact node and
// commits the success against the original invocation.
func TestRetryAfterRestartRerunsFailedNodeRoot(t *testing.T) {
	pinSinkRootEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	writeRetryAfterRestartWorkflow(t, workspaceDir)
	configPath := retryRootConfig(t, root, workspaceDir)
	counter := filepath.Join(t.TempDir(), "counter")

	// First boot: fail the node once under the default halt policy.
	ds, err := initDomain(ctx, configPath)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	seedBuiltStack(t, ds)
	// Assembly-only root: admit it and settle first registration, as serve's
	// onReady does; without it every dispatch waits on registration.
	settleRunnerInventoryForTest(t, ds)
	id, _, err := ds.eng.Trigger(adminCtxForLocalUser(t, ds), "retry-after-restart", map[string]any{"counter": counter}, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		inst, err := ds.instanceRepo.Get(ctx, id)
		return err == nil && inst.State == instance.StateFailed
	}, 30*time.Second, 25*time.Millisecond, "the first script failure must fail the run")
	ds.eng.Shutdown()

	inv := openInvocationFor(t, ds, id, "work")
	progress, budget, reopened, err := ds.mobility.Commits.LoadRetryState(ctx, inv)
	require.NoError(t, err)
	require.True(t, progress.Exhausted, "a halt-policy failure exhausts the visit")
	assert.Equal(t, 1, progress.Attempt)
	assert.Nil(t, budget, "an exhausted journal that was never reopened has a NULL budget")
	assert.Zero(t, reopened)
	require.NotNil(t, progress.LastExecution)
	originalExecID := progress.LastExecution.ID

	trace, err := ds.eng.GetTrace(adminCtxForLocalUser(t, ds), id)
	require.NoError(t, err)
	require.Len(t, trace, 1, "the first boot executes the node exactly once")
	assert.Equal(t, originalExecID, trace[0].ID)
	assert.Equal(t, instance.NodeStatusFailed, trace[0].Status)
	assert.Equal(t, 1, trace[0].Attempt)
	assert.Equal(t, 1, retryRootCounterLines(t, counter), "exactly one native script invocation")

	// Close the entire first stack, including its database owner lock.
	ds.Close(ctx)

	// Second boot on the same files.
	reopenedStack, err := initDomain(ctx, configPath)
	require.NoError(t, err)
	t.Cleanup(func() { reopenedStack.Close(context.Background()) })
	seedBuiltStack(t, reopenedStack)
	// Assembly-only root: admit it and settle first registration, as serve's
	// onReady does; without it every dispatch waits on registration.
	settleRunnerInventoryForTest(t, reopenedStack)
	same, err := reopenedStack.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	require.Equal(t, instance.StateFailed, same.State, "the failed instance survives the restart")

	require.NoError(t, reopenedStack.eng.Retry(adminCtxForLocalUser(t, reopenedStack), id, nil))
	require.Eventually(t, func() bool {
		inst, err := reopenedStack.instanceRepo.Get(ctx, id)
		return err == nil && inst.State.IsTerminal()
	}, 30*time.Second, 25*time.Millisecond, "the manual retry must reach a terminal state")
	reopenedStack.eng.Shutdown()

	final, err := reopenedStack.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	require.Equal(t, instance.StateCompleted, final.State, "a manual retry reruns the failed node")
	assert.Equal(t, 2, retryRootCounterLines(t, counter), "the script runs again exactly once")

	workOutput, ok := final.Variables["work"].(map[string]any)
	require.True(t, ok, "the successful node output is persisted in variables: %#v", final.Variables["work"])
	assert.Equal(t, true, workOutput["ok"])
	assert.Equal(t, "done", workOutput["output"])

	trace, err = reopenedStack.eng.GetTrace(adminCtxForLocalUser(t, reopenedStack), id)
	require.NoError(t, err)
	require.Len(t, trace, 2, "one failed attempt 1 and one succeeded attempt 2")
	var failedExec, succeededExec *instance.NodeExecution
	for i := range trace {
		ex := &trace[i]
		if ex.ID == originalExecID {
			failedExec = ex
		} else {
			succeededExec = ex
		}
	}
	require.NotNil(t, failedExec, "the original failed execution is preserved")
	assert.Equal(t, instance.NodeStatusFailed, failedExec.Status)
	assert.Equal(t, 1, failedExec.Attempt)
	require.NotNil(t, succeededExec, "a distinct attempt 2 execution was written")
	assert.Equal(t, instance.NodeStatusSucceeded, succeededExec.Status)
	assert.Equal(t, 2, succeededExec.Attempt)
	assert.Equal(t, "work", succeededExec.NodeID)

	// Real invocation, ledger and commit sinks.
	jobs, err := reopenedStack.runners.ledger.ListByRun(ctx, id)
	require.NoError(t, err)
	require.Len(t, jobs, 2, "one job per attempt")
	var second runner.Job
	for _, j := range jobs {
		if j.Key.Attempt == 2 {
			second = j
		}
	}
	assert.Equal(t, inv, second.Key.InvocationID, "attempt 2 reuses the original visit")
	assert.Equal(t, "node", second.Key.OperationID)
	assert.Equal(t, id, second.Key.RunID)
	assert.Equal(t, runner.JobCompleted, second.State)

	failureExecs := rrStrings(t, reopenedStack, `SELECT execution_id FROM node_retry_failures WHERE invocation_id = ? AND attempt = 1`, inv.String())
	assert.Equal(t, []string{originalExecID.String()}, failureExecs, "the original failure receipt is preserved")
	committedInv := rrStrings(t, reopenedStack, `SELECT invocation_id FROM step_commits WHERE run_id = ?`, id.String())
	assert.Equal(t, []string{inv.String()}, committedInv, "the success commits against the same visit")
	committedExec := rrStrings(t, reopenedStack, `SELECT execution_id FROM step_commits WHERE run_id = ? AND invocation_id = ?`, id.String(), inv.String())
	assert.Equal(t, []string{succeededExec.ID.String()}, committedExec)

	progress, budget, reopened, err = reopenedStack.mobility.Commits.LoadRetryState(ctx, inv)
	require.NoError(t, err)
	require.NotNil(t, budget, "the manual reopen persists a budget")
	assert.Equal(t, 2, *budget)
	assert.Equal(t, 1, reopened)
	assert.Equal(t, 2, progress.Attempt)
}

func retryRootCounterLines(t *testing.T, path string) int {
	t.Helper()
	return p3CountLines(t, path)
}

// TestManualRetryRestartAdoptsRunningAttempt drives the real P3 stack: a
// manual Retry reopens the exhausted visit and launches attempt 2 on the
// remote runner; an abrupt restart while that attempt is live must adopt the
// same job instead of launching a third attempt.
func TestManualRetryRestartAdoptsRunningAttempt(t *testing.T) {
	ctx := context.Background()
	st := bootP3Stack(t, map[string]p3Workflow{"p3-adopt": {manifest: p3AdoptManifest, files: p3Files(nil)}}, "")
	script, err := os.ReadFile(st.runnerClaude)
	require.NoError(t, err)
	script = []byte(strings.Replace(string(script), "  P3-HOLD)\n", `  P3-HOLD)
    if [ ! -f "$gate/manual.failed" ]; then
      touch "$gate/manual.failed"
      echo 'transient native execution failure' >&2
      exit 17
    fi
`, 1))
	require.NoError(t, os.WriteFile(st.runnerClaude, script, 0o700))
	mac := startWorkspaceRunner(t, st, "manual-retry-mac", runneragent.OpAgent)
	id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-adopt", nil, "normal")
	require.NoError(t, err)
	firstDS := st.ds
	t.Cleanup(func() {
		st.release(t, "hold")
		_ = firstDS.eng.Cancel(adminCtxForLocalUser(t, firstDS), id)
	})

	require.Eventually(t, func() bool {
		inst, err := st.ds.instanceRepo.Get(ctx, id)
		return err == nil && inst.State == instance.StateFailed
	}, 30*time.Second, 25*time.Millisecond, "the first native failure must fail the halt-policy run")
	st.ds.eng.Shutdown()

	inv := p3RetryInvocation(t, st, id)
	progress, budget, reopened, err := st.ds.mobility.Commits.LoadRetryState(ctx, inv)
	require.NoError(t, err)
	require.True(t, progress.Exhausted, "the halt failure exhausts the visit")
	assert.Equal(t, 1, progress.Attempt)
	assert.Nil(t, budget)
	assert.Zero(t, reopened)

	require.NoError(t, st.ds.eng.Retry(adminCtxForLocalUser(t, st.ds), id, nil))
	progress, budget, reopened, err = st.ds.mobility.Commits.LoadRetryState(ctx, inv)
	require.NoError(t, err)
	require.NotNil(t, budget, "the manual Retry reopens the visit")
	assert.Equal(t, 2, *budget)
	assert.Equal(t, 1, reopened)
	assert.Equal(t, 2, progress.Attempt)
	assert.False(t, progress.Exhausted)
	assert.Nil(t, progress.RetryNotBefore, "a halted visit is immediately eligible on manual retry")

	st.awaitFile(t, "hold.started", 30*time.Second)
	jobs, err := st.ds.runners.ledger.ListByRun(ctx, id)
	require.NoError(t, err)
	require.Len(t, jobs, 2, "attempt 1 failed and attempt 2 is running")
	var live runner.Job
	for _, j := range jobs {
		if j.Key.Attempt == 2 {
			live = j
		}
	}
	require.NotEqual(t, uuid.Nil, live.ID)
	assert.Equal(t, runner.JobRunning, live.State)
	assert.Equal(t, inv, live.Key.InvocationID)
	assert.Equal(t, "node", live.Key.OperationID)
	assert.Equal(t, id, live.Key.RunID)

	mac.conn.cut()
	st.crashAndRestart(t)
	secondDS := st.ds
	t.Cleanup(func() { _ = secondDS.eng.Cancel(adminCtxForLocalUser(t, secondDS), id) })
	mac.conn.allow()
	st.release(t, "hold")
	p3RequireCompleted(t, st.ds, id, 60*time.Second)

	assert.Equal(t, 2, st.tagCount(t, "P3-HOLD"), "the live manual attempt is adopted, not relaunched")
	assert.Equal(t, []string{"1:failed", "2:succeeded"}, rrStrings(t, st.ds,
		`SELECT attempt || ':' || status FROM node_executions WHERE instance_id = ? ORDER BY attempt`, id.String()))
	assert.Equal(t, []string{live.ID.String()}, rrStrings(t, st.ds,
		`SELECT id FROM runner_jobs WHERE run_id = ? AND state = 'completed'`, id.String()))

	jobs, err = st.ds.runners.ledger.ListByRun(ctx, id)
	require.NoError(t, err)
	require.Len(t, jobs, 2, "no third job is created")
	var completed runner.Job
	for _, j := range jobs {
		if j.Key.Attempt == 2 {
			completed = j
		}
	}
	assert.Equal(t, live.ID, completed.ID, "attempt 2 completes under the same job id")
	assert.Equal(t, live.Key, completed.Key, "adoption keeps the exact invocation/attempt/operation key")
	assert.Equal(t, runner.JobCompleted, completed.State)
	assert.NotEmpty(t, rrStrings(t, st.ds,
		`SELECT kind FROM pool_events WHERE run_id = ? AND json_extract(detail, '$.jobId') = ? AND kind = ?`,
		id.String(), live.ID.String(), runner.EventJobAdopted))

	progress, budget, reopened, err = st.ds.mobility.Commits.LoadRetryState(ctx, inv)
	require.NoError(t, err)
	require.NotNil(t, budget)
	assert.Equal(t, 2, *budget)
	assert.Equal(t, 1, reopened, "recovery does not grant a second reopen")
	assert.Equal(t, 2, progress.Attempt)
	assert.Contains(t, p3Output(t, st.ds, id, "hold"), "step2,|")
}

func retryDelayManifest(name string, defaultPolicy bool, delaySeconds, failThrough int) string {
	policy := fmt.Sprintf(`"errorBehavior":{"type":"retry","retries":1,"retryDelaySeconds":%d},`, delaySeconds)
	defaultPolicyJSON := ""
	if defaultPolicy {
		policy = ""
		defaultPolicyJSON = fmt.Sprintf(`"defaultErrorBehavior":{"type":"retry","retries":1,"retryDelaySeconds":%d},`, delaySeconds)
	}
	return fmt.Sprintf(`{
  "name": %q, "description": "native failures under a two-attempt retry policy", "inputs": [{"name": "counter", "type": "string", "required": true}, {"name": "gate", "type": "string", "required": true}],
  %s
  "nodes": [{"id": "fail", "type": "tool_call", "entrypoint": true,
    %s
    "config": {"command": "sh", "args": ["-c", "echo run >> \"$1\"; n=$(grep -c '^run$' \"$1\"); if [ \"$n\" -eq 3 ]; then touch \"$2.started\"; i=0; while [ ! -f \"$2.release\" ]; do i=$((i+1)); [ \"$i\" -lt 2400 ] || exit 91; sleep .05; done; fi; if [ \"$n\" -le %d ]; then exit 17; fi; echo '{}'", "sh", "{{counter}}", "{{gate}}"]}}],
  "edges": []
}`, name, defaultPolicyJSON, policy, failThrough)
}

// TestManualRetryRestartPreservesRemainingDelay drives the file-backed P3
// stack through a manual reopen of a two-attempt retry budget, a restart inside
// the attempt-4 delay, and the exhausting variant.
func TestManualRetryRestartPreservesRemainingDelay(t *testing.T) {
	// The window must outlast a full race-instrumented stack boot (migrations
	// plus recovery) while still leaving a known portion of the deadline after
	// the restart, so attempt 4 still waits for the original deadline.
	const delay = 20 * time.Second
	cases := []struct {
		name          string
		defaultPolicy bool
		failThrough   int
		exhausting    bool
	}{
		{name: "explicit node policy succeeds at attempt 4", defaultPolicy: false, failThrough: 3},
		{name: "workflow default policy succeeds at attempt 4", defaultPolicy: true, failThrough: 3},
		{name: "exhausting variant", defaultPolicy: false, failThrough: 4, exhausting: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			manifest := retryDelayManifest("p3-manual-delay", tc.defaultPolicy, int(delay/time.Second), tc.failThrough)
			st := bootP3Stack(t, map[string]p3Workflow{"p3-manual-delay": {manifest: manifest}}, "")
			counter := filepath.Join(t.TempDir(), "counter")
			gate := filepath.Join(st.gateDir, "attempt3")
			t.Cleanup(func() { st.release(t, "attempt3") })
			id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-manual-delay", map[string]any{"counter": counter, "gate": gate}, "normal")
			require.NoError(t, err)
			cancelOn := func(ds *domainStack) {
				t.Cleanup(func() { _ = ds.eng.Cancel(adminCtxForLocalUser(t, ds), id) })
			}
			cancelOn(st.ds)

			// Attempts 1 and 2 exhaust the configured two-attempt policy.
			require.Eventually(t, func() bool {
				inst, err := st.ds.instanceRepo.Get(ctx, id)
				return err == nil && inst.State == instance.StateFailed
			}, 30*time.Second, 25*time.Millisecond, "the configured retry budget exhausts at attempt 2")
			st.ds.eng.Shutdown()
			require.Equal(t, 2, p3CountLines(t, counter))

			inv := p3RetryInvocation(t, st, id)
			progress, budget, reopened, err := st.ds.mobility.Commits.LoadRetryState(ctx, inv)
			require.NoError(t, err)
			require.True(t, progress.Exhausted)
			require.Equal(t, 2, progress.Attempt)
			require.Nil(t, budget)
			require.Zero(t, reopened)

			require.NoError(t, st.ds.eng.Retry(adminCtxForLocalUser(t, st.ds), id, nil))
			progress, budget, reopened, err = st.ds.mobility.Commits.LoadRetryState(ctx, inv)
			require.NoError(t, err)
			require.NotNil(t, budget, "the manual Retry grants the captured two-attempt budget again")
			assert.Equal(t, 4, *budget)
			assert.Equal(t, 1, reopened)
			assert.Equal(t, 3, progress.Attempt)
			assert.False(t, progress.Exhausted)
			assert.Nil(t, progress.RetryNotBefore, "the reopened attempt is immediately eligible")

			// Hold attempt 3 so the reopened state is observed before its
			// failure can advance the journal to attempt 4.
			st.awaitFile(t, "attempt3.started", 15*time.Second)
			require.Equal(t, 3, p3CountLines(t, counter), "attempt 3 is held before journaling attempt 4")
			st.release(t, "attempt3")

			// Attempt 3 fails and journals attempt 4 with its absolute deadline.
			var thirdProgressRetryAt *time.Time
			require.Eventually(t, func() bool {
				p, b, r, lerr := st.ds.mobility.Commits.LoadRetryState(ctx, inv)
				if lerr != nil || p.Exhausted || p.Attempt != 4 || p.RetryNotBefore == nil || p.LastExecution == nil || p.LastExecution.Attempt != 3 {
					return false
				}
				if b == nil || *b != 4 || r != 1 {
					return false
				}
				thirdProgressRetryAt = p.RetryNotBefore
				return true
			}, 15*time.Second, 20*time.Millisecond, "attempt 3's failure must persist a live attempt 4 with a deadline")
			deadline := *thirdProgressRetryAt
			require.Equal(t, 3, p3CountLines(t, counter), "attempt 4 has not run yet")
			require.Empty(t, rrStrings(t, st.ds,
				`SELECT id FROM runner_jobs WHERE run_id = ? AND attempt = 4`, id.String()), "attempt 4 is not assigned inside the delay")

			// Let a known portion of the delay elapse, then abruptly restart.
			time.Sleep(2 * time.Second)
			require.True(t, time.Now().Before(deadline), "some of the original delay must remain before reboot")
			rebootAt := time.Now()
			st.crashAndRestart(t)
			cancelOn(st.ds)
			require.True(t, time.Now().Before(deadline), "the rebuilt stack boots while some original delay remains")

			restarted, restartedBudget, restartedReopened, err := st.ds.mobility.Commits.LoadRetryState(ctx, inv)
			require.NoError(t, err)
			require.Equal(t, 4, restarted.Attempt)
			require.False(t, restarted.Exhausted)
			require.NotNil(t, restarted.RetryNotBefore)
			assert.True(t, deadline.Equal(*restarted.RetryNotBefore), "the same absolute deadline survives the restart")
			assert.Equal(t, 4, *restartedBudget)
			assert.Equal(t, 1, restartedReopened)
			require.NotNil(t, restarted.LastExecution)
			assert.Equal(t, 3, restarted.LastExecution.Attempt, "the last failed execution survives")

			if tc.exhausting {
				require.Eventually(t, func() bool {
					inst, ierr := st.ds.instanceRepo.Get(ctx, id)
					if ierr != nil || inst.State != instance.StateFailed {
						return false
					}
					p, b, r, lerr := st.ds.mobility.Commits.LoadRetryState(ctx, inv)
					return lerr == nil && p.Exhausted && p.Attempt == 4 && p.RetryNotBefore == nil &&
						p.LastExecution != nil && p.LastExecution.Attempt == 4 && b != nil && *b == 4 && r == 1
				}, 30*time.Second, 25*time.Millisecond, "attempt 4 exhausts the reopened budget at 4")
				st.ds.eng.Shutdown()

				assert.Equal(t, 4, p3CountLines(t, counter), "no fifth native call")
				assert.Equal(t, []string{"1:failed", "2:failed", "3:failed", "4:failed"}, rrStrings(t, st.ds,
					`SELECT attempt || ':' || status FROM node_executions WHERE instance_id = ? AND node_id = 'fail' ORDER BY attempt`, id.String()))
				assert.Len(t, rrStrings(t, st.ds, `SELECT id FROM runner_jobs WHERE run_id = ?`, id.String()), 4)

				st.crashAndRestart(t)
				cancelOn(st.ds)
				inst, err := st.ds.instanceRepo.Get(ctx, id)
				require.NoError(t, err)
				assert.Equal(t, instance.StateFailed, inst.State, "the exhausted terminal state survives the rebuild")
				p, b, r, err := st.ds.mobility.Commits.LoadRetryState(ctx, inv)
				require.NoError(t, err)
				assert.True(t, p.Exhausted)
				assert.Equal(t, 4, p.Attempt)
				assert.Nil(t, p.RetryNotBefore)
				assert.Equal(t, 4, *b)
				assert.Equal(t, 1, r)
				assert.Equal(t, 4, p3CountLines(t, counter), "the rebuild launches no fifth call")
				assert.Equal(t, []string{"1:failed", "2:failed", "3:failed", "4:failed"}, rrStrings(t, st.ds,
					`SELECT attempt || ':' || status FROM node_executions WHERE instance_id = ? AND node_id = 'fail' ORDER BY attempt`, id.String()))
				assert.Len(t, rrStrings(t, st.ds, `SELECT id FROM runner_jobs WHERE run_id = ?`, id.String()), 4)
				return
			}

			p3RequireCompleted(t, st.ds, id, 30*time.Second)
			st.ds.eng.Shutdown()

			assert.Equal(t, 4, p3CountLines(t, counter), "exactly four native calls")
			assert.Equal(t, []string{"1:failed", "2:failed", "3:failed", "4:succeeded"}, rrStrings(t, st.ds,
				`SELECT attempt || ':' || status FROM node_executions WHERE instance_id = ? AND node_id = 'fail' ORDER BY attempt`, id.String()))
			jobs, err := st.ds.runners.ledger.ListByRun(ctx, id)
			require.NoError(t, err)
			require.Len(t, jobs, 4)
			var fourth runner.Job
			for _, j := range jobs {
				assert.Equal(t, inv, j.Key.InvocationID, "every attempt belongs to the original visit")
				assert.Equal(t, id, j.Key.RunID)
				assert.Equal(t, "node", j.Key.OperationID)
				if j.Key.Attempt == 4 {
					fourth = j
				}
			}
			require.NotEqual(t, uuid.Nil, fourth.ID)
			assert.Equal(t, runner.JobCompleted, fourth.State)
			assert.False(t, fourth.CreatedAt.Before(deadline), "attempt 4 is assigned at or after the persisted deadline")
			margin := time.Second
			assert.True(t, fourth.CreatedAt.Before(rebootAt.Add(delay-margin)),
				"attempt 4 honors the original deadline instead of waiting a fresh full delay from the reboot: created=%s reboot=%s deadline=%s",
				fourth.CreatedAt, rebootAt, deadline)

			assert.Len(t, rrStrings(t, st.ds, `SELECT execution_id FROM step_commits WHERE run_id = ?`, id.String()), 1,
				"one committed success")
			inst, err := st.ds.instanceRepo.Get(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, instance.StateCompleted, inst.State)
			finalProgress, finalBudget, finalReopened, err := st.ds.mobility.Commits.LoadRetryState(ctx, inv)
			require.NoError(t, err)
			assert.Equal(t, 4, finalProgress.Attempt)
			assert.Equal(t, 4, *finalBudget)
			assert.Equal(t, 1, finalReopened, "one durable reopen for the visit")
		})
	}
}
