package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	runnerprobe "github.com/arbitron/arbitron/adapter/runner/probe"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const startupKeylessWorkflow = "startup-keyless"

func writeStartupKeylessWorkflow(t *testing.T, f *startupFixture) {
	t.Helper()
	writeWorkflow(t, f.workspace, startupKeylessWorkflow, `{
  "name": "startup-keyless", "description": "keyless chat + process", "inputs": [],
  "nodes": [
    {"id": "ask", "type": "llm_call", "entrypoint": true,
     "config": {"model_profile": "fixed", "templateFile": "templates/p.md"}},
    {"id": "run", "type": "script",
     "config": {"scriptFile": "scripts/emit.sh", "interpreter": "/bin/sh", "timeoutSeconds": 30}}
  ],
  "edges": [{"source": "ask", "target": "run"}]
}`)
	writePinTemplate(t, f.workspace, startupKeylessWorkflow)
	scripts := filepath.Join(f.workspace, "users", localDefaultUser.String(), startupKeylessWorkflow, "scripts")
	require.NoError(t, os.MkdirAll(scripts, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(scripts, "emit.sh"), []byte("#!/bin/sh\nprintf '{\"answer\":42}\\n'\n"), 0o700))
}

func writeStartupChildInputWorkflows(t *testing.T, f *startupFixture) {
	t.Helper()
	writeWorkflow(t, f.workspace, "startup-child-input", `{
  "name": "startup-child-input", "description": "spawn with prepared input", "inputs": [],
  "nodes": [
    {"id": "spawn", "type": "spawn_workflow", "entrypoint": true,
     "config": {"childWorkflow": "startup-input-child", "spawnMode": "fire_and_forget", "model_profile": "fixed"}}
  ],
  "edges": []
}`)
	writeWorkflow(t, f.workspace, "startup-input-child", `{
  "name": "startup-input-child", "description": "child with one required input",
  "inputs": [{"name": "topic", "type": "string", "description": "topic", "required": true}],
  "nodes": [
    {"id": "done", "type": "transform", "entrypoint": true,
     "config": {"operations": [{"variable": "finished", "operation": "set", "value": true}]}}
  ],
  "edges": []
}`)
}

func setStartupLLMTimeout(t *testing.T, f *startupFixture, seconds int) {
	t.Helper()
	b, err := os.ReadFile(f.configPath)
	require.NoError(t, err)
	insert := "llm:\n  timeoutseconds: " + itoa(seconds) + "\n  binarypath:"
	updated := strings.Replace(string(b), "llm:\n  binarypath:", insert, 1)
	require.NotEqual(t, string(b), updated)
	require.NoError(t, os.WriteFile(f.configPath, []byte(updated), 0o600))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func startupJobs(t *testing.T, ds *domainStack, run uuid.UUID) []runner.Job {
	t.Helper()
	jobs, err := adaptsqlite.NewRunnerLedgerRepo(ds.db).ListByRun(context.Background(), run)
	require.NoError(t, err)
	return jobs
}

func waitStartupWait(t *testing.T, ds *domainStack, run uuid.UUID, wantRegistration bool, timeout time.Duration) runner.Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		jobs := startupJobs(t, ds, run)
		for _, j := range jobs {
			if j.State == runner.JobQueued && j.Wait != nil {
				hasReg := strings.Contains(j.Wait.Detail, "registration")
				if hasReg == wantRegistration {
					return j
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("job for run %s did not enter wait registration=%v: %+v", run, wantRegistration, jobs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func startupAttemptCount(t *testing.T, ds *domainStack, jobID uuid.UUID) int {
	t.Helper()
	n, err := adaptsqlite.NewRunnerLedgerRepo(ds.db).Attempts(context.Background(), jobID)
	require.NoError(t, err)
	return len(n)
}

func startupJobsByNode(t *testing.T, ds *domainStack, run uuid.UUID) map[string]runner.Job {
	t.Helper()
	out := map[string]runner.Job{}
	for _, j := range startupJobs(t, ds, run) {
		out[j.NodeID] = j
	}
	return out
}

func requireStartupJobsCompleted(t *testing.T, ds *domainStack, run uuid.UUID) map[string]runner.Job {
	t.Helper()
	byNode := startupJobsByNode(t, ds, run)
	require.Contains(t, byNode, "ask")
	require.Contains(t, byNode, "run")
	for node, j := range byNode {
		require.Equal(t, runner.JobCompleted, j.State, "node %s job %+v", node, j)
		require.Equal(t, string(runner.BuiltInRunnerID), string(j.RunnerID), "node %s", node)
		require.NotEmpty(t, j.ResultRef, "node %s result ref", node)
	}
	require.Equal(t, rwAnthropic, byNode["ask"].SourceID, "chat uses the detected Anthropic subscription source")
	return byNode
}

// TestRunnerRegistrationTimeoutWiring exercises the real routed chat/process
// ports before readiness: each uses its configured operation timeout as the
// independent registration-wait budget, abandons only the queued intent, and
// never spends an offer or transient attempt.
func TestRunnerRegistrationTimeoutWiring(t *testing.T) {
	f := newStartupFixture(t, 5)
	setStartupLLMTimeout(t, f, 1)
	writeStartupChildInputWorkflows(t, f)
	var fetches, providerCalls atomic.Int32
	runnerFake := newRetryCountedRunner(f.claudeBin)
	ds, err := startMCPStack(context.Background(), f.configPath, f.deps(runnerFake, &fetches, &providerCalls))
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	admin := adminCtxForLocalUser(t, ds)

	makeIdentityCtx := func(nodeID, operationID string, kind engine.OperationKind) (context.Context, uuid.UUID) {
		t.Helper()
		runID := uuid.New()
		require.NoError(t, ds.instanceRepo.Create(admin, &instance.Instance{
			ID: runID, OwnerID: localDefaultUser, WorkflowName: "timeout-wiring",
			WorkflowSnapshot: map[string]any{}, Variables: map[string]any{}, State: instance.StateRunning,
			Priority: instance.PriorityNormal, ModelPinsVersion: instance.ModelPinsVersionSnapshot, ModelPins: map[string]string{},
		}))
		inv, err := ds.invocations.Begin(admin, runID, nodeID)
		require.NoError(t, err)
		stepCtx := engine.ContextWithStepIdentity(admin, engine.StepIdentity{
			RunID: runID, NodeID: nodeID, InvocationID: inv.ID, OperationID: operationID,
			Kind: kind, Attempt: 1,
		})
		return stepCtx, runID
	}
	makeRunCtx := func(nodeID string) (context.Context, uuid.UUID) {
		return makeIdentityCtx(nodeID, nodeID, engine.OperationNode)
	}

	t.Run("chat uses configured llm timeout", func(t *testing.T) {
		b, err := ds.profileResolver.Resolve(admin, "fixed")
		require.NoError(t, err)
		sel, err := ds.runners.chats.ChatProviderFor(b)
		require.NoError(t, err)
		ctx, runID := makeRunCtx("chat")
		start := time.Now()
		_, err = sel.Chat(ctx, engine.ChatRequest{Model: b.Model, Prompt: "hello"})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		elapsed := time.Since(start)
		if elapsed < 900*time.Millisecond || elapsed > 3*time.Second {
			t.Fatalf("chat registration timeout elapsed %v, want the configured 1s budget", elapsed)
		}
		jobs := startupJobs(t, ds, runID)
		require.Len(t, jobs, 1)
		assert.Equal(t, runner.JobFailed, jobs[0].State)
		assert.Zero(t, startupAttemptCount(t, ds, jobs[0].ID))
		assert.Zero(t, runnerFake.total(), "expiry launches no version probe before readiness")
	})

	t.Run("agent mission override and default budgets", func(t *testing.T) {
		b := provider.ResolvedBinding{Kind: provider.ProfileKindAgent, Provider: "claude-cli", Backend: "claude-code", Model: "claude-sonnet-4-5"}
		sel, err := ds.runners.agents.AgentProviderFor(b)
		require.NoError(t, err)
		for _, tc := range []struct {
			name     string
			budget   time.Duration
			min, max time.Duration
		}{
			{"mission override", 700 * time.Millisecond, 550 * time.Millisecond, 2500 * time.Millisecond},
			{"llm default", 0, 900 * time.Millisecond, 3 * time.Second},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx, runID := makeRunCtx("agent-" + strings.ReplaceAll(tc.name, " ", "-"))
				start := time.Now()
				_, err := sel.RunAgent(ctx, engine.AgentMission{Model: b.Model, Prompt: "hello", Timeout: tc.budget})
				require.ErrorIs(t, err, context.DeadlineExceeded)
				elapsed := time.Since(start)
				if elapsed < tc.min || elapsed > tc.max {
					t.Fatalf("agent registration timeout elapsed %v, want budget %v", elapsed, tc.budget)
				}
				jobs := startupJobs(t, ds, runID)
				require.Len(t, jobs, 1)
				assert.Equal(t, runner.JobFailed, jobs[0].State)
				assert.Equal(t, runner.OpAgent, jobs[0].Op)
				assert.Zero(t, startupAttemptCount(t, ds, jobs[0].ID))
				_, _, models := runnerFake.counts()
				assert.Zero(t, models, "registration expiry launches no model call")
				assert.Zero(t, rwCountJobs(ds.db, "state IN ('offered','running')"))
			})
		}
	})

	t.Run("interactive first and subsequent streams use llm timeout", func(t *testing.T) {
		b, err := ds.profileResolver.Resolve(admin, "fixed")
		require.NoError(t, err)
		sel, err := ds.runners.streams.StreamProviderFor(b)
		require.NoError(t, err)
		for _, tc := range []struct{ name, opID, sessionID string }{
			{"first stream", "turn/1", ""},
			{"subsequent stream", "turn/2", "session-1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx, runID := makeIdentityCtx("talk", tc.opID, engine.OperationTurn)
				start := time.Now()
				ch, err := sel.StreamChat(ctx, engine.ChatRequest{Model: b.Model, Prompt: "hello", SessionID: tc.sessionID, WorkDir: f.workspace})
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Nil(t, ch)
				elapsed := time.Since(start)
				if elapsed < 900*time.Millisecond || elapsed > 3*time.Second {
					t.Fatalf("interactive stream registration timeout elapsed %v, want the configured 1s budget", elapsed)
				}
				jobs := startupJobs(t, ds, runID)
				require.Len(t, jobs, 1)
				assert.Equal(t, runner.JobFailed, jobs[0].State)
				assert.Equal(t, runner.OpStream, jobs[0].Op)
				assert.Zero(t, startupAttemptCount(t, ds, jobs[0].ID))
				_, _, models := runnerFake.counts()
				assert.Zero(t, models, "registration expiry launches no stream call")
				assert.Zero(t, rwCountJobs(ds.db, "state IN ('offered','running')"))
			})
		}
	})

	t.Run("child-input chat uses llm timeout", func(t *testing.T) {
		start := time.Now()
		id, _, err := ds.eng.Trigger(admin, "startup-child-input", map[string]any{}, "normal")
		require.NoError(t, err)
		job := waitStartupWait(t, ds, id, true, 5*time.Second)
		assert.Equal(t, runner.OpChat, job.Op)
		assert.Equal(t, "node/child-input", job.Key.OperationID)
		assert.Equal(t, runner.WaitCapacity, job.Wait.Kind)
		require.Eventually(t, func() bool {
			for _, j := range startupJobs(t, ds, id) {
				if j.ID == job.ID {
					return j.State == runner.JobFailed && j.Wait == nil
				}
			}
			return false
		}, 4*time.Second, 20*time.Millisecond, "child-input registration wait abandons the intent")
		elapsed := time.Since(start)
		if elapsed < 900*time.Millisecond || elapsed > 4*time.Second {
			t.Fatalf("child-input registration timeout elapsed %v, want the configured 1s budget", elapsed)
		}
		assert.Zero(t, startupAttemptCount(t, ds, job.ID))
		assert.Zero(t, rwCountJobs(ds.db, "state IN ('offered','running')"))
		_, _, models := runnerFake.counts()
		assert.Zero(t, models, "child-input registration expiry launches no chat call")
		require.Eventually(t, func() bool {
			inst, err := ds.instanceRepo.Get(admin, id)
			return err == nil && inst.State == instance.StateFailed
		}, 4*time.Second, 20*time.Millisecond)
		assert.Empty(t, childrenOf(t, ds, id))
	})

	t.Run("tool_call explicit timeout and no-timeout cancellation", func(t *testing.T) {
		ctx, runID := makeRunCtx("tool-explicit")
		start := time.Now()
		_, err := ds.runners.process.RunProcess(ctx, engine.ProcessSpec{
			Kind: engine.ProcessToolCall, Command: "/bin/sh", Args: []string{"-c", "true"}, TimeoutSecs: 1,
		})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		elapsed := time.Since(start)
		if elapsed < 900*time.Millisecond || elapsed > 3*time.Second {
			t.Fatalf("tool_call registration timeout elapsed %v, want its 1s spec budget", elapsed)
		}
		jobs := startupJobs(t, ds, runID)
		require.Len(t, jobs, 1)
		assert.Equal(t, runner.JobFailed, jobs[0].State)
		assert.Equal(t, runner.OpProcess, jobs[0].Op)
		assert.Zero(t, startupAttemptCount(t, ds, jobs[0].ID))
		assert.Zero(t, rwCountJobs(ds.db, "state IN ('offered','running')"))

		ctx0, run0 := makeRunCtx("tool-zero")
		ctx0, cancel := context.WithCancel(ctx0)
		done := make(chan error, 1)
		go func() {
			_, err := ds.runners.process.RunProcess(ctx0, engine.ProcessSpec{
				Kind: engine.ProcessToolCall, Command: "/bin/sh", Args: []string{"-c", "true"}, TimeoutSecs: 0,
			})
			done <- err
		}()
		waitStartupWait(t, ds, run0, true, 3*time.Second)
		cancel()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("zero-timeout tool_call registration wait did not honor cancellation")
		}
		jobs0 := startupJobs(t, ds, run0)
		require.Len(t, jobs0, 1)
		assert.Equal(t, runner.JobFailed, jobs0[0].State)
		assert.Zero(t, startupAttemptCount(t, ds, jobs0[0].ID))
		assert.Zero(t, rwCountJobs(ds.db, "state IN ('offered','running')"))
	})

	t.Run("confirmation uses configured bounded timeout", func(t *testing.T) {
		confirmer := runnerprobe.NewDispatchConfirmer(adaptsqlite.NewProfileRepo(ds.db), filepath.Join(f.workspace, ".runner-confirm"), time.Second)
		confirmer.Attach(ds.runners.dispatcher)
		src := runner.Source{
			ID: rwAnthropic, Kind: runner.CredAnthropicSubscription, Families: []modelidentity.Family{"anthropic"},
			Health: runner.SourceHealth{ConfirmationModel: "claude-sonnet-4-5"},
		}
		start := time.Now()
		err := confirmer.Confirm(context.Background(), src)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		elapsed := time.Since(start)
		if elapsed < 900*time.Millisecond || elapsed > 3*time.Second {
			t.Fatalf("confirmation registration timeout elapsed %v, want the configured 1s budget", elapsed)
		}
		var jobID, state string
		require.NoError(t, ds.db.QueryRow(`SELECT id, state FROM runner_jobs WHERE operation_id = 'probe/confirm' ORDER BY created_at DESC LIMIT 1`).Scan(&jobID, &state))
		assert.Equal(t, "failed", state)
		var attempts int
		require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM runner_job_attempts WHERE job_id = ?`, jobID).Scan(&attempts))
		assert.Zero(t, attempts)
		assert.Zero(t, rwCountJobs(ds.db, "operation_id = 'probe/confirm' AND state IN ('offered','running')"))
		_, _, models := runnerFake.counts()
		assert.Zero(t, models, "confirmation registration expiry launches no model call")
	})

	t.Run("real confirmation waits for registration with fresh operation budget", func(t *testing.T) {
		fresh := newStartupFixture(t, 5)
		var fetches, providerCalls atomic.Int32
		runnerFake := newRetryCountedRunner(fresh.claudeBin)
		ctx, cancel := context.WithCancel(context.Background())
		ds, err := startMCPStack(ctx, fresh.configPath, fresh.deps(runnerFake, &fetches, &providerCalls))
		require.NoError(t, err)
		t.Cleanup(func() {
			cancel()
			ds.Close(context.Background())
		})
		pipe := startStartupPipe(t, ds)
		confirmer := runnerprobe.NewDispatchConfirmer(adaptsqlite.NewProfileRepo(ds.db), filepath.Join(fresh.workspace, ".runner-confirm"), 2*time.Second)
		confirmer.Attach(ds.runners.dispatcher)
		src := runner.Source{
			ID: rwAnthropic, Kind: runner.CredAnthropicSubscription, Families: []modelidentity.Family{"anthropic"},
			Health: runner.SourceHealth{ConfirmationModel: "claude-sonnet-4-5"},
		}
		confirmWaiting := func() bool {
			var n int
			err := ds.db.QueryRow(`SELECT COUNT(*) FROM runner_jobs WHERE operation_id = 'probe/confirm' AND state = 'queued' AND wait LIKE '%registration%'`).Scan(&n)
			return err == nil && n > 0
		}
		latestConfirm := func() (string, string) {
			var id, state string
			require.NoError(t, ds.db.QueryRow(`SELECT id, state FROM runner_jobs WHERE operation_id = 'probe/confirm' ORDER BY rowid DESC LIMIT 1`).Scan(&id, &state))
			return id, state
		}
		confirmAttempts := func(id string) int {
			var n int
			require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM runner_job_attempts WHERE job_id = ?`, id).Scan(&n))
			return n
		}

		// A caller cancellation during the registration wait is preserved and
		// abandons only the queued confirmation intent.
		cancelCtx, cancelCall := context.WithCancel(context.Background())
		cancelDone := make(chan error, 1)
		go func() { cancelDone <- confirmer.Confirm(cancelCtx, src) }()
		require.Eventually(t, confirmWaiting, 3*time.Second, 10*time.Millisecond, "confirmation did not enter the registration wait")
		assert.Zero(t, rwCountJobs(ds.db, "operation_id = 'probe/confirm' AND state IN ('offered','running')"))
		_, _, models := runnerFake.counts()
		assert.Zero(t, models, "no confirmation model call before readiness")
		cancelCall()
		select {
		case err := <-cancelDone:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("caller cancellation did not end the confirmation registration wait")
		}
		id, state := latestConfirm()
		assert.Equal(t, "failed", state)
		assert.Zero(t, confirmAttempts(id), "registration cancellation consumes no execution attempt")
		assert.False(t, ds.runners.registration.registered(), "cancelled confirmation does not admit registration")

		// Wait for registration, then let the real confirmation execute past the
		// original registration deadline within its fresh operation budget.
		execGate := make(chan struct{})
		runnerFake.SetModelGate(execGate)
		start := time.Now()
		successDone := make(chan error, 1)
		go func() { successDone <- confirmer.Confirm(context.Background(), src) }()
		require.Eventually(t, confirmWaiting, 3*time.Second, 10*time.Millisecond, "confirmation did not wait for registration")
		time.Sleep(1200 * time.Millisecond)
		pipe.initialize(2 * time.Second)
		pipe.initialized()
		awaitStartupRegistration(t, ds, 5*time.Second)
		require.Eventually(t, func() bool {
			_, _, models := runnerFake.counts()
			return models >= 1
		}, 3*time.Second, 10*time.Millisecond, "the placed confirmation reached the actual adapter")
		time.Sleep(1100 * time.Millisecond)
		close(execGate)
		select {
		case err := <-successDone:
			require.NoError(t, err)
		case <-time.After(3 * time.Second):
			t.Fatal("confirmation did not complete within its fresh operation budget")
		}
		assert.Greater(t, time.Since(start), 2*time.Second, "confirmation execution outlasted the original registration deadline")
		id, state = latestConfirm()
		assert.Equal(t, "completed", state)
		assert.Equal(t, 1, confirmAttempts(id))
		assert.Zero(t, rwCountJobs(ds.db, "operation_id = 'probe/confirm' AND state IN ('offered','running')"))

		// After readiness the real confirmation's own operation timeout expires
		// execution, releases the slot and records the classified failure.
		blocked := make(chan struct{})
		runnerFake.SetModelGate(blocked)
		_, _, beforeModels := runnerFake.counts()
		short := runnerprobe.NewDispatchConfirmer(adaptsqlite.NewProfileRepo(ds.db), filepath.Join(fresh.workspace, ".runner-confirm"), 500*time.Millisecond)
		short.Attach(ds.runners.dispatcher)
		start = time.Now()
		err = short.Confirm(context.Background(), src)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		elapsed := time.Since(start)
		if elapsed < 400*time.Millisecond || elapsed > 2*time.Second {
			t.Fatalf("confirmation execution timeout elapsed %v, want its 500ms operation budget", elapsed)
		}
		id, state = latestConfirm()
		assert.Equal(t, "failed", state)
		assert.Equal(t, 1, confirmAttempts(id))
		_, _, afterModels := runnerFake.counts()
		assert.Greater(t, afterModels, beforeModels, "execution expiry happens after the model call started")
		assert.Zero(t, rwCountJobs(ds.db, "operation_id = 'probe/confirm' AND state IN ('offered','running')"))

		// The caller's cancellation remains in force during execution.
		_, _, beforeModels = runnerFake.counts()
		long := runnerprobe.NewDispatchConfirmer(adaptsqlite.NewProfileRepo(ds.db), filepath.Join(fresh.workspace, ".runner-confirm"), 5*time.Second)
		long.Attach(ds.runners.dispatcher)
		execCtx, cancelExec := context.WithCancel(context.Background())
		execDone := make(chan error, 1)
		go func() { execDone <- long.Confirm(execCtx, src) }()
		require.Eventually(t, func() bool {
			_, _, models := runnerFake.counts()
			return models > beforeModels
		}, 2*time.Second, 10*time.Millisecond, "confirmation execution did not start")
		cancelExec()
		select {
		case err := <-execDone:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("caller cancellation did not end confirmation execution")
		}
		id, state = latestConfirm()
		assert.Equal(t, "failed", state)
		assert.Equal(t, 1, confirmAttempts(id))
		assert.Zero(t, rwCountJobs(ds.db, "operation_id = 'probe/confirm' AND state IN ('offered','running')"))
	})

	t.Run("process explicit timeout and no-timeout cancellation", func(t *testing.T) {
		ctx, runID := makeRunCtx("proc-explicit")
		start := time.Now()
		_, err := ds.runners.process.RunProcess(ctx, engine.ProcessSpec{
			Kind: engine.ProcessScript, Command: "/bin/sh", Args: []string{"-c", "true"}, TimeoutSecs: 1,
		})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		elapsed := time.Since(start)
		if elapsed < 900*time.Millisecond || elapsed > 3*time.Second {
			t.Fatalf("process explicit timeout elapsed %v, want its 1s spec budget", elapsed)
		}
		jobs := startupJobs(t, ds, runID)
		require.Len(t, jobs, 1)
		assert.Equal(t, runner.JobFailed, jobs[0].State)
		assert.Zero(t, startupAttemptCount(t, ds, jobs[0].ID))

		ctx0, run0 := makeRunCtx("proc-zero")
		ctx0, cancel := context.WithCancel(ctx0)
		done := make(chan error, 1)
		go func() {
			_, err := ds.runners.process.RunProcess(ctx0, engine.ProcessSpec{
				Kind: engine.ProcessScript, Command: "/bin/sh", Args: []string{"-c", "true"}, TimeoutSecs: 0,
			})
			done <- err
		}()
		waitStartupWait(t, ds, run0, true, 3*time.Second)
		cancel()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("zero-timeout process registration wait did not honor cancellation")
		}
		jobs0 := startupJobs(t, ds, run0)
		require.Len(t, jobs0, 1)
		assert.Equal(t, runner.JobFailed, jobs0[0].State)
		assert.Zero(t, startupAttemptCount(t, ds, jobs0[0].ID))
		assert.Zero(t, rwCountJobs(ds.db, "state IN ('offered','running')"))
	})
	t.Run("independent execution budgets through actual adapters", func(t *testing.T) {
		fresh := newStartupFixture(t, 5)
		setStartupLLMTimeout(t, fresh, 1)
		writeStartupKeylessWorkflow(t, fresh)
		writeStartupChildInputWorkflows(t, fresh)
		writeWorkflow(t, fresh.workspace, "startup-agent-work", `{
  "name": "startup-agent-work", "description": "agent through routed port", "inputs": [],
  "nodes": [
    {"id": "work", "type": "agent_call", "entrypoint": true,
     "config": {"model_profile": "startup-agent", "templateFile": "templates/p.md", "timeoutSeconds": 2}}
  ],
  "edges": []
}`)
		writePinTemplate(t, fresh.workspace, "startup-agent-work")
		writeWorkflow(t, fresh.workspace, "startup-tool-ok", `{
  "name": "startup-tool-ok", "description": "tool_call through routed process port", "inputs": [],
  "nodes": [
    {"id": "tool", "type": "tool_call", "entrypoint": true,
     "config": {"command": "/bin/sh", "args": ["-c", "printf '{\"ok\":true}'"], "timeoutSeconds": 1}}
  ],
  "edges": []
}`)
		writeWorkflow(t, fresh.workspace, "startup-tool-expire", `{
  "name": "startup-tool-expire", "description": "tool_call execution timeout", "inputs": [],
  "nodes": [
    {"id": "tool", "type": "tool_call", "entrypoint": true,
     "config": {"command": "/bin/sh", "args": ["-c", "/bin/sleep 5"], "timeoutSeconds": 1}}
  ],
  "edges": []
}`)

		var fetches, providerCalls atomic.Int32
		runnerFake := newRetryCountedRunner(fresh.claudeBin)
		deps := fresh.deps(runnerFake, &fetches, &providerCalls)
		invTicks := make(chan time.Time)
		healthTicks := make(chan time.Time)
		deps.RunnerTicker = func(time.Duration) (<-chan time.Time, func()) { return invTicks, func() {} }
		deps.RunnerHealthTicker = func(time.Duration) (<-chan time.Time, func()) { return healthTicks, func() {} }
		ctx, cancel := context.WithCancel(context.Background())
		ds, err := startMCPStack(ctx, fresh.configPath, deps)
		require.NoError(t, err)
		t.Cleanup(func() {
			cancel()
			ds.Close(context.Background())
		})
		admin := adminCtxForLocalUser(t, ds)
		pipe := startStartupPipe(t, ds)
		makeIdentityCtx := func(nodeID, operationID string, kind engine.OperationKind) (context.Context, uuid.UUID) {
			t.Helper()
			runID := uuid.New()
			require.NoError(t, ds.instanceRepo.Create(admin, &instance.Instance{
				ID: runID, OwnerID: localDefaultUser, WorkflowName: "timeout-wiring",
				WorkflowSnapshot: map[string]any{}, Variables: map[string]any{}, State: instance.StateRunning,
				Priority: instance.PriorityNormal, ModelPinsVersion: instance.ModelPinsVersionSnapshot, ModelPins: map[string]string{},
			}))
			inv, err := ds.invocations.Begin(admin, runID, nodeID)
			require.NoError(t, err)
			stepCtx := engine.ContextWithStepIdentity(admin, engine.StepIdentity{
				RunID: runID, NodeID: nodeID, InvocationID: inv.ID, OperationID: operationID,
				Kind: kind, Attempt: 1,
			})
			return stepCtx, runID
		}
		makeRunCtx := func(nodeID string) (context.Context, uuid.UUID) {
			return makeIdentityCtx(nodeID, nodeID, engine.OperationNode)
		}

		// Near-deadline readiness: the chat node waits on registration, then the
		// real adapter executes past the original registration deadline and still
		// succeeds within its own full configured budget.
		gate := make(chan struct{})
		runnerFake.SetModelGate(gate)
		start := time.Now()
		id, _, err := ds.eng.Trigger(admin, startupKeylessWorkflow, map[string]any{}, "normal")
		require.NoError(t, err)
		waiting := waitStartupWait(t, ds, id, true, 5*time.Second)
		assert.Equal(t, runner.WaitCapacity, waiting.Wait.Kind)
		time.Sleep(500 * time.Millisecond)
		pipe.initialize(2 * time.Second)
		pipe.initialized()
		awaitStartupRegistration(t, ds, 5*time.Second)
		require.Eventually(t, func() bool {
			_, _, models := runnerFake.counts()
			return models >= 1
		}, 3*time.Second, 10*time.Millisecond, "the placed chat reached the actual adapter")
		time.Sleep(600 * time.Millisecond)
		close(gate)
		require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, id).State)
		assert.Greater(t, time.Since(start), time.Second, "execution outlasted the original registration deadline")
		requireStartupJobsCompleted(t, ds, id)

		// The same actual chat adapter's own timeout expires execution after
		// readiness, releasing the slot and recording the classified failure.
		blocked := make(chan struct{})
		runnerFake.SetModelGate(blocked)
		b, err := ds.profileResolver.Resolve(admin, "fixed")
		require.NoError(t, err)
		chatSel, err := ds.runners.chats.ChatProviderFor(b)
		require.NoError(t, err)
		expCtx, expRun := makeRunCtx("expire-chat")
		start = time.Now()
		_, err = chatSel.Chat(expCtx, engine.ChatRequest{Model: b.Model, Prompt: "hello", WorkDir: fresh.workspace})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		elapsed := time.Since(start)
		if elapsed < 900*time.Millisecond || elapsed > 3*time.Second {
			t.Fatalf("chat execution timeout elapsed %v, want its configured 1s budget", elapsed)
		}
		jobs := startupJobs(t, ds, expRun)
		require.Len(t, jobs, 1)
		assert.Equal(t, runner.JobFailed, jobs[0].State)
		assert.Equal(t, runner.OpChat, jobs[0].Op)
		assert.Equal(t, 1, startupAttemptCount(t, ds, jobs[0].ID))
		assert.Zero(t, rwCountJobs(ds.db, "run_id = '"+expRun.String()+"' AND state IN ('offered','running')"))

		// Actual process adapter timeout after readiness likewise fails cleanly.
		expToolID, _, err := ds.eng.Trigger(admin, "startup-tool-expire", map[string]any{}, "normal")
		require.NoError(t, err)
		start = time.Now()
		require.Equal(t, instance.StateFailed, waitTerminal(t, ds, expToolID).State)
		elapsed = time.Since(start)
		if elapsed < 900*time.Millisecond || elapsed > 4*time.Second {
			t.Fatalf("tool_call execution timeout elapsed %v, want its 1s spec budget", elapsed)
		}
		toolExpJobs := startupJobs(t, ds, expToolID)
		require.Len(t, toolExpJobs, 1)
		assert.Equal(t, runner.JobFailed, toolExpJobs[0].State)
		assert.Equal(t, runner.OpProcess, toolExpJobs[0].Op)
		assert.Equal(t, 1, startupAttemptCount(t, ds, toolExpJobs[0].ID))
		assert.Zero(t, rwCountJobs(ds.db, "run_id = '"+expToolID.String()+"' AND state IN ('offered','running')"))

		runnerFake.SetModelGate(nil)

		// Interactive first and follow-up streams execute through the real
		// routed stream selector and Claude chat stream adapter.
		streamSel, err := ds.runners.streams.StreamProviderFor(b)
		require.NoError(t, err)
		for _, tc := range []struct{ name, opID, sessionID string }{
			{"first stream", "turn/1", ""},
			{"subsequent stream", "turn/2", "session-1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sctx, srun := makeIdentityCtx("talk", tc.opID, engine.OperationTurn)
				ch, err := streamSel.StreamChat(sctx, engine.ChatRequest{Model: b.Model, Prompt: "hello", SessionID: tc.sessionID, WorkDir: fresh.workspace})
				require.NoError(t, err)
				sawDone := false
				for chunk := range ch {
					require.NoError(t, chunk.Error)
					if chunk.Done {
						sawDone = true
					}
				}
				require.True(t, sawDone)
				streamJobs := startupJobs(t, ds, srun)
				require.Len(t, streamJobs, 1)
				assert.Equal(t, runner.JobCompleted, streamJobs[0].State)
				assert.Equal(t, runner.OpStream, streamJobs[0].Op)
			})
		}

		// Agent path through the real routed agent selector and Claude agent adapter.
		_, _, err = ds.profileSvc.Create(admin, provider.Profile{Alias: "startup-agent", Kind: provider.ProfileKindAgent, Backend: "claude-code", Model: "claude-sonnet-4-5"})
		require.NoError(t, err)
		agentID, _, err := ds.eng.Trigger(admin, "startup-agent-work", map[string]any{}, "normal")
		require.NoError(t, err)
		require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, agentID).State)
		agentJobs := startupJobs(t, ds, agentID)
		require.Len(t, agentJobs, 1)
		assert.Equal(t, runner.JobCompleted, agentJobs[0].State)
		assert.Equal(t, runner.OpAgent, agentJobs[0].Op)
		assert.Equal(t, rwAnthropic, agentJobs[0].SourceID)

		// Child-input chat through the real spawn executor and routed chat selector.
		runnerFake.SetResult(`{"topic":"prepared"}`)
		childParentID, _, err := ds.eng.Trigger(admin, "startup-child-input", map[string]any{}, "normal")
		require.NoError(t, err)
		require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, childParentID).State)
		childJobs := startupJobs(t, ds, childParentID)
		require.Len(t, childJobs, 1)
		assert.Equal(t, runner.JobCompleted, childJobs[0].State)
		assert.Equal(t, runner.OpChat, childJobs[0].Op)
		assert.Equal(t, "node/child-input", childJobs[0].Key.OperationID)
		assert.Equal(t, rwAnthropic, childJobs[0].SourceID)
		children := childrenOf(t, ds, childParentID)
		require.Len(t, children, 1)
		require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, children[0].ID).State)
		child, err := ds.instanceRepo.Get(admin, children[0].ID)
		require.NoError(t, err)
		assert.Equal(t, "prepared", child.Variables["topic"])
		runnerFake.SetResult("")

		// tool_call through the real routed process port and local process adapter.
		toolID, _, err := ds.eng.Trigger(admin, "startup-tool-ok", map[string]any{}, "normal")
		require.NoError(t, err)
		require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, toolID).State)
		toolJobs := startupJobs(t, ds, toolID)
		require.Len(t, toolJobs, 1)
		assert.Equal(t, runner.JobCompleted, toolJobs[0].State)
		assert.Equal(t, runner.OpProcess, toolJobs[0].Op)

		// Bounded quota confirmation executes through the real DispatchConfirmer,
		// dispatcher, built-in runner and confirmation adapter once admitted.
		confirmer := runnerprobe.NewDispatchConfirmer(adaptsqlite.NewProfileRepo(ds.db), filepath.Join(fresh.workspace, ".runner-confirm"), 2*time.Second)
		confirmer.Attach(ds.runners.dispatcher)
		src := runner.Source{
			ID: rwAnthropic, Kind: runner.CredAnthropicSubscription, Families: []modelidentity.Family{"anthropic"},
			Health: runner.SourceHealth{ConfirmationModel: "claude-sonnet-4-5"},
		}
		require.NoError(t, confirmer.Confirm(context.Background(), src))
		var confirmState string
		require.NoError(t, ds.db.QueryRow(`SELECT state FROM runner_jobs WHERE operation_id = 'probe/confirm' ORDER BY created_at DESC LIMIT 1`).Scan(&confirmState))
		assert.Equal(t, "completed", confirmState)
	})
}
