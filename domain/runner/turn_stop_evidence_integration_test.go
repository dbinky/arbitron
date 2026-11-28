package runner_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	adaptbuiltin "github.com/arbitron/arbitron/adapter/runner/builtin"
	"github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// permitAfterStop drives the actual supervisor and durable launch permit. A
// stop made before fencing would reopen Permit and authorize a late writer.
type permitAfterStop struct {
	t          *testing.T
	supervisor *adaptbuiltin.ProcessSupervisor
	store      runner.BuiltInProcessStore
}

func (s permitAfterStop) StopAndWait(ctx context.Context, f runner.Fence) error {
	if err := s.supervisor.StopAndWait(ctx, f); err != nil {
		return err
	}
	require.ErrorIs(s.t, s.store.Permit(ctx, f), runner.ErrFenced, "no relaunch between stop acknowledgement and replay proof")
	return nil
}

func TestTurnStopEvidence_DurableStopPreventsOldPermitRelaunch(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "recovery.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, sqlite.RunMigrations(db))
	run, invocation, jobID := uuid.New(), uuid.New(), uuid.New()
	_, err = db.Exec(`INSERT INTO runner_jobs (id, run_id, invocation_id, operation_id, attempt, node_id, op, group_kind, runner_id, generation, state, created_at, updated_at)
		VALUES (?, ?, ?, 'turn/2', 1, 'talk', 'process', 'none', 'builtin', 1, 'running', '2026-11-28T00:00:00Z', '2026-11-28T00:00:00Z')`, jobID.String(), run.String(), invocation.String())
	require.NoError(t, err)
	ledger := sqlite.NewRunnerLedgerRepo(db)
	job, err := ledger.Get(ctx, jobID)
	require.NoError(t, err)
	store := sqlite.NewBuiltInProcessRepo(db)
	require.NoError(t, store.Permit(ctx, job.Fence()))
	supervisor := adaptbuiltin.NewProcessSupervisor(store, adaptbuiltin.SupervisorOptions{})
	evidence, err := runner.NewTurnStopEvidence(runner.TurnStopEvidenceDeps{
		Registry: sqlite.NewRunnerRegistryRepo(db), Presence: sePresence{}, Ledger: ledger,
		Stopper: permitAfterStop{t: t, supervisor: supervisor, store: store},
		Started: time.Now().Add(-time.Hour), Grace: time.Minute,
	})
	require.NoError(t, err)
	intent := engine.TurnIntent{ID: uuid.New(), RunID: run, InvocationID: invocation, OperationID: "turn/2"}
	proof, err := evidence.CanReplayTurn(ctx, intent, []runner.Job{job})
	require.NoError(t, err)
	assert.Equal(t, intent.ID, proof.IntentID)
	assert.Equal(t, []engine.JobFenceRef{{JobID: job.ID, RunnerID: string(job.RunnerID), Generation: job.Generation}}, proof.Jobs)
	got, err := ledger.Get(ctx, jobID)
	require.NoError(t, err)
	assert.Equal(t, runner.JobFailed, got.State)
	process, found, err := store.Get(ctx, job.Fence())
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, runner.ProcessStopped, process.State)
}
