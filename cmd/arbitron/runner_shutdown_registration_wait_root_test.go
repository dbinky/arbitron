package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const runnerShutdownRegistrationWaitManifest = `{
  "name": "shutdown-registration-wait",
  "description": "one real script with an explicit retry policy",
  "inputs": [{"name": "counter", "type": "string", "required": true}],
  "nodes": [
    {"id": "work", "type": "script", "entrypoint": true,
     "errorBehavior": {"type": "retry", "retries": 1},
     "config": {"scriptFile": "run.sh", "args": ["{{counter}}"]}}
  ],
  "edges": []
}`

const runnerShutdownRegistrationWaitScript = `#!/bin/sh
counter="$1"
echo run >> "$counter"
printf '{"ok":true,"output":"done"}\n'
`

// shutdownRegistrationBootGuard joins one composition-root Close with an
// independent failure fallback. The fallback runs only when the test fails or
// Close was never joined, after the asserted deadline, and cancels only the
// pending test run so the first stack's database stays live for cleanup.
type shutdownRegistrationBootGuard struct {
	t       *testing.T
	ds      *domainStack
	mu      sync.Mutex
	runID   uuid.UUID
	started bool
	done    chan struct{}
	closed  bool
}

func newShutdownRegistrationBootGuard(t *testing.T, ds *domainStack) *shutdownRegistrationBootGuard {
	g := &shutdownRegistrationBootGuard{t: t, ds: ds, done: make(chan struct{})}
	t.Cleanup(g.cleanup)
	return g
}

func (g *shutdownRegistrationBootGuard) setPendingRun(id uuid.UUID) {
	g.mu.Lock()
	g.runID = id
	g.mu.Unlock()
}

func (g *shutdownRegistrationBootGuard) startClose() <-chan struct{} {
	g.mu.Lock()
	if !g.started {
		g.started = true
		go func() {
			defer close(g.done)
			g.ds.Close(context.Background())
		}()
	}
	done := g.done
	g.mu.Unlock()
	return done
}

func (g *shutdownRegistrationBootGuard) markClosed() {
	g.mu.Lock()
	g.closed = true
	g.runID = uuid.Nil
	g.mu.Unlock()
}

func (g *shutdownRegistrationBootGuard) closeWithin(timeout time.Duration, what string) {
	g.t.Helper()
	done := g.startClose()
	select {
	case <-done:
		g.markClosed()
	case <-time.After(timeout):
		g.t.Fatalf("%s did not complete within %s", what, timeout)
	}
}

func (g *shutdownRegistrationBootGuard) cleanup() {
	g.mu.Lock()
	closed, runID := g.closed, g.runID
	g.mu.Unlock()
	if closed {
		return
	}
	if runID != uuid.Nil {
		_ = g.ds.eng.Cancel(adminCtxForLocalUser(g.t, g.ds), runID)
	}
	done := g.startClose()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		g.t.Log("failure cleanup did not join the already-started stack Close")
	}
}

func shutdownRegistrationRetryCounts(t *testing.T, ds *domainStack, invID uuid.UUID) (int, int) {
	t.Helper()
	var progress, failures int
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM node_retry_progress WHERE invocation_id = ?`, invID.String()).Scan(&progress))
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM node_retry_failures WHERE invocation_id = ?`, invID.String()).Scan(&failures))
	return progress, failures
}

func shutdownRegistrationCounterLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	require.NoError(t, err)
	return countNewlines(b)
}

func countNewlines(b []byte) int {
	n := 0
	for _, c := range b {
		if c == '\n' {
			n++
		}
	}
	return n
}

type shutdownRegistrationBootState struct {
	jobID        uuid.UUID
	jobKey       runner.JobKey
	generation   int64
	nodeID       string
	invocationID uuid.UUID
}

func assertShutdownRegistrationPreShutdown(t *testing.T, ds *domainStack, runID uuid.UUID, st shutdownRegistrationBootState) {
	t.Helper()
	ctx := context.Background()
	inst, err := ds.instanceRepo.Get(ctx, runID)
	require.NoError(t, err)
	require.Equal(t, instance.StateRunning, inst.State)
	require.NotNil(t, inst.CurrentNodeID)
	require.Equal(t, st.nodeID, *inst.CurrentNodeID)

	ledger := adaptsqlite.NewRunnerLedgerRepo(ds.db)
	jobs, err := ledger.ListByRun(ctx, runID)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	job := jobs[0]
	assert.Equal(t, st.jobID, job.ID)
	assert.Equal(t, st.jobKey, job.Key)
	assert.Equal(t, st.generation, job.Generation)
	assert.Equal(t, runner.JobQueued, job.State)
	assert.Equal(t, runner.OpProcess, job.Op)
	assert.Equal(t, st.nodeID, job.NodeID)
	assert.Empty(t, job.RunnerID)
	assert.Empty(t, job.SourceID)
	assert.Nil(t, job.LeaseUntil)
	require.NotNil(t, job.Wait)
	assert.Equal(t, runner.WaitCapacity, job.Wait.Kind)
	assert.Contains(t, job.Wait.Detail, "registration")

	attempts, err := ledger.Attempts(ctx, job.ID)
	require.NoError(t, err)
	assert.Empty(t, attempts, "no runner assignment exists before shutdown")

	execs, err := adaptsqlite.NewNodeExecutionRepo(ds.db).ListByInstance(ctx, runID)
	require.NoError(t, err)
	assert.Empty(t, execs, "the waiting node has no execution record")

	progressRows, failureRows := shutdownRegistrationRetryCounts(t, ds, st.invocationID)
	assert.Zero(t, progressRows)
	assert.Zero(t, failureRows)
	commits := adaptsqlite.NewStepCommitRepo(ds.db)
	progress, budget, reopened, err := commits.LoadRetryState(ctx, st.invocationID)
	require.NoError(t, err)
	assert.Equal(t, 1, progress.Attempt)
	assert.Nil(t, progress.RetryNotBefore)
	assert.Nil(t, progress.LastExecution)
	assert.Nil(t, budget)
	assert.Zero(t, reopened)
	next, err := commits.NextRetryAttempt(ctx, st.invocationID)
	require.NoError(t, err)
	assert.Equal(t, 1, next)
}

func verifyShutdownRegistrationFirstBootPersisted(t *testing.T, dbPath string, runID uuid.UUID, st shutdownRegistrationBootState, counter string) {
	t.Helper()
	ctx := context.Background()
	db, err := adaptsqlite.Open(dbPath)
	require.NoError(t, err)
	defer db.Close()

	instRepo := adaptsqlite.NewInstanceRepo(db)
	inst, err := instRepo.Get(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateRunning, inst.State, "shutdown leaves the run running")
	require.NotNil(t, inst.CurrentNodeID)
	assert.Equal(t, st.nodeID, *inst.CurrentNodeID)

	invRepo := adaptsqlite.NewInvocationRepo(db)
	inv, err := invRepo.Get(ctx, st.invocationID)
	require.NoError(t, err)
	assert.Nil(t, inv.CommittedAt, "the original visit remains open")

	ledger := adaptsqlite.NewRunnerLedgerRepo(db)
	jobs, err := ledger.ListByRun(ctx, runID)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	job := jobs[0]
	assert.Equal(t, st.jobID, job.ID)
	assert.Equal(t, st.jobKey, job.Key)
	assert.Equal(t, st.generation, job.Generation)
	assert.Equal(t, runner.JobQueued, job.State)
	assert.Empty(t, job.RunnerID)
	assert.Empty(t, job.SourceID)
	assert.Nil(t, job.LeaseUntil)
	attempts, err := ledger.Attempts(ctx, job.ID)
	require.NoError(t, err)
	assert.Empty(t, attempts, "no reservation or assignment attempt was recorded")

	execs, err := adaptsqlite.NewNodeExecutionRepo(db).ListByInstance(ctx, runID)
	require.NoError(t, err)
	assert.Empty(t, execs, "no node execution or failure trace was persisted")

	var progressRows, failureRows int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM node_retry_progress WHERE invocation_id = ?`, st.invocationID.String()).Scan(&progressRows))
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM node_retry_failures WHERE invocation_id = ?`, st.invocationID.String()).Scan(&failureRows))
	assert.Zero(t, progressRows)
	assert.Zero(t, failureRows)

	commits := adaptsqlite.NewStepCommitRepo(db)
	progress, budget, reopened, err := commits.LoadRetryState(ctx, st.invocationID)
	require.NoError(t, err)
	assert.Equal(t, 1, progress.Attempt)
	assert.Nil(t, progress.RetryNotBefore)
	assert.Nil(t, progress.LastExecution)
	assert.Nil(t, budget)
	assert.Zero(t, reopened)
	next, err := commits.NextRetryAttempt(ctx, st.invocationID)
	require.NoError(t, err)
	assert.Equal(t, 1, next)

	assert.Zero(t, shutdownRegistrationCounterLines(t, counter), "no native script invocation happened before shutdown")
}

// TestRunnerShutdownReleasesRegistrationWaitRoot drives the real composition
// root through a shutdown while its first dispatch waits for this boot's first
// registration, then boots again and recovers the same open attempt.
func TestRunnerShutdownReleasesRegistrationWaitRoot(t *testing.T) {
	ctx := context.Background()
	f := newStartupFixture(t, 60)
	writeWorkflow(t, f.workspace, "shutdown-registration-wait", runnerShutdownRegistrationWaitManifest)
	workflowDir := filepath.Join(f.workspace, "users", localDefaultUser.String(), "shutdown-registration-wait")
	require.NoError(t, os.WriteFile(filepath.Join(workflowDir, "run.sh"), []byte(runnerShutdownRegistrationWaitScript), 0o700))
	counter := filepath.Join(t.TempDir(), "counter")

	var fetches, providerCalls atomic.Int32
	firstRunner := newRetryCountedRunner(f.claudeBin)
	ds, err := startMCPStack(ctx, f.configPath, f.deps(firstRunner, &fetches, &providerCalls))
	require.NoError(t, err)
	guard := newShutdownRegistrationBootGuard(t, ds)

	admin := adminCtxForLocalUser(t, ds)
	id, _, err := ds.eng.Trigger(admin, "shutdown-registration-wait", map[string]any{"counter": counter}, "normal")
	require.NoError(t, err)
	guard.setPendingRun(id)

	// The first stack is deliberately not admitted: registration stays open.
	select {
	case <-ds.runners.registration.FirstSuccess():
		t.Fatal("first registration success must remain open before stdio admission")
	default:
	}

	job := waitStartupWait(t, ds, id, true, 10*time.Second)
	require.Equal(t, runner.OpProcess, job.Op)
	require.Equal(t, runner.WaitCapacity, job.Wait.Kind)
	require.Contains(t, job.Wait.Detail, "registration")
	inst, err := ds.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, inst.CurrentNodeID)
	nodeID := *inst.CurrentNodeID
	require.Equal(t, "work", nodeID)
	invID := openInvocationFor(t, ds, id, nodeID)

	state := shutdownRegistrationBootState{
		jobID: job.ID, jobKey: job.Key, generation: job.Generation,
		nodeID: nodeID, invocationID: invID,
	}
	assertShutdownRegistrationPreShutdown(t, ds, id, state)
	assert.Zero(t, shutdownRegistrationCounterLines(t, counter))

	guard.closeWithin(10*time.Second, "first stack shutdown with a registration waiter")

	verifyShutdownRegistrationFirstBootPersisted(t, f.dbPath, id, state, counter)

	// Second boot on the same files with fresh external I/O dependencies.
	var fetches2, providerCalls2 atomic.Int32
	secondRunner := newRetryCountedRunner(f.claudeBin)
	secondDS, err := startMCPStack(ctx, f.configPath, f.deps(secondRunner, &fetches2, &providerCalls2))
	require.NoError(t, err)
	guard2 := newShutdownRegistrationBootGuard(t, secondDS)
	guard2.setPendingRun(id)

	require.Eventually(t, func() bool {
		for _, w := range secondDS.eng.Walkers() {
			if w.InstanceID == id && w.NodeID == nodeID {
				return true
			}
		}
		return false
	}, 10*time.Second, 20*time.Millisecond, "startup recovery must re-enter the same running node while registration is pending")
	select {
	case <-secondDS.runners.registration.FirstSuccess():
		t.Fatal("second boot registration must stay pending until stdio admission")
	default:
	}
	beforeAdmission, err := adaptsqlite.NewRunnerLedgerRepo(secondDS.db).ListByRun(ctx, id)
	require.NoError(t, err)
	require.Len(t, beforeAdmission, 1)
	assert.Equal(t, state.jobID, beforeAdmission[0].ID)
	assert.Equal(t, state.jobKey, beforeAdmission[0].Key)
	assert.Equal(t, state.generation, beforeAdmission[0].Generation)
	assert.Equal(t, runner.JobQueued, beforeAdmission[0].State)

	pipe := startStartupPipe(t, secondDS)
	pipe.initialize(2 * time.Second)
	pipe.initialized()
	awaitStartupRegistration(t, secondDS, 10*time.Second)

	final := waitTerminal(t, secondDS, id)
	require.Equal(t, instance.StateCompleted, final.State, "the recovered run completes once registration succeeds")
	require.Eventually(t, func() bool {
		for _, w := range secondDS.eng.Walkers() {
			if w.InstanceID == id {
				return false
			}
		}
		return true
	}, 10*time.Second, 20*time.Millisecond, "the recovered walker must join")

	require.Equal(t, 1, shutdownRegistrationCounterLines(t, counter), "the script runs exactly once across both boots")
	execs, err := adaptsqlite.NewNodeExecutionRepo(secondDS.db).ListByInstance(ctx, id)
	require.NoError(t, err)
	require.Len(t, execs, 1)
	assert.Equal(t, nodeID, execs[0].NodeID)
	assert.Equal(t, 1, execs[0].Attempt)
	assert.Equal(t, instance.NodeStatusSucceeded, execs[0].Status)
	assert.Equal(t, map[string]any{"ok": true, "output": "done"}, execs[0].Output)

	invRepo := adaptsqlite.NewInvocationRepo(secondDS.db)
	committed, err := invRepo.Get(ctx, state.invocationID)
	require.NoError(t, err)
	assert.NotNil(t, committed.CommittedAt, "the original invocation commits once")
	var invocationCount int
	require.NoError(t, secondDS.db.QueryRow(`SELECT COUNT(*) FROM node_invocations WHERE run_id = ? AND node_id = ?`, id.String(), nodeID).Scan(&invocationCount))
	assert.Equal(t, 1, invocationCount, "no extra visit is started")

	progressRows, failureRows := shutdownRegistrationRetryCounts(t, secondDS, state.invocationID)
	assert.Zero(t, progressRows)
	assert.Zero(t, failureRows, "the release spend no retry and journals no failure")

	ledger := adaptsqlite.NewRunnerLedgerRepo(secondDS.db)
	jobs, err := ledger.ListByRun(ctx, id)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	job = jobs[0]
	assert.Equal(t, state.jobID, job.ID)
	assert.Equal(t, state.jobKey, job.Key)
	assert.Equal(t, runner.JobCompleted, job.State)
	assert.Equal(t, state.generation+1, job.Generation, "the recovered attempt is the first placement of the original intent")
	attempts, err := ledger.Attempts(ctx, job.ID)
	require.NoError(t, err)
	require.Len(t, attempts, 1)
	assert.Equal(t, "completed", attempts[0].Outcome, "one successful assignment attempt")

	pipe.close()
	guard2.closeWithin(10*time.Second, "second stack shutdown")
}
