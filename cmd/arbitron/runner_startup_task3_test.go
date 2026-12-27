package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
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
	var fetches, providerCalls atomic.Int32
	runnerFake := newRetryCountedRunner(f.claudeBin)
	ds, err := startMCPStack(context.Background(), f.configPath, f.deps(runnerFake, &fetches, &providerCalls))
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	admin := adminCtxForLocalUser(t, ds)

	makeRunCtx := func(nodeID string) (context.Context, uuid.UUID) {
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
			RunID: runID, NodeID: nodeID, InvocationID: inv.ID, OperationID: nodeID,
			Kind: engine.OperationNode, Attempt: 1,
		})
		return stepCtx, runID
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
}
