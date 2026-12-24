package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// retryState is everything LoadRetryState reports, comparable as one value.
type retryState struct {
	Progress engine.RetryProgress
	Budget   *int
	Reopened int
}

func loadRetryStateValue(t *testing.T, repo *StepCommitRepo, inv uuid.UUID) retryState {
	t.Helper()
	p, budget, reopened, err := repo.LoadRetryState(context.Background(), inv)
	require.NoError(t, err)
	return retryState{Progress: p, Budget: budget, Reopened: reopened}
}

func assertRetryState(t *testing.T, got retryState, attempt int, exhausted bool, budget *int, reopened int, lastExec uuid.UUID) {
	t.Helper()
	assert.Equal(t, attempt, got.Progress.Attempt, "attempt")
	assert.Equal(t, exhausted, got.Progress.Exhausted, "exhausted")
	assert.Equal(t, budget, got.Budget, "budget")
	assert.Equal(t, reopened, got.Reopened, "reopened")
	require.NotNil(t, got.Progress.LastExecution)
	assert.Equal(t, lastExec, got.Progress.LastExecution.ID, "last execution")
}

// failureReceipts returns the invocation's journaled executions by attempt.
func failureReceipts(t *testing.T, db *sql.DB, inv uuid.UUID) map[int]string {
	t.Helper()
	rows, err := db.Query(`SELECT attempt, execution_id FROM node_retry_failures WHERE invocation_id = ?`, inv.String())
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	got := map[int]string{}
	for rows.Next() {
		var attempt int
		var exec string
		require.NoError(t, rows.Scan(&attempt, &exec))
		got[attempt] = exec
	}
	require.NoError(t, rows.Err())
	return got
}

func executionCount(t *testing.T, db *sql.DB, run uuid.UUID) int {
	t.Helper()
	execs, err := NewNodeExecutionRepo(db).ListByInstance(context.Background(), run)
	require.NoError(t, err)
	return len(execs)
}

func intPtr(v int) *int { return &v }

func TestRetryProgress_ReopenedBudgetRoot(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "arbitron.db")
	db := openStepDB(t, path)
	t.Cleanup(func() { _ = db.Close() })
	run, inv := seedOpenInvocation(t, db)
	repo := NewStepCommitRepo(db)
	restart := func() {
		require.NoError(t, db.Close())
		db = openStepDB(t, path)
		repo = NewStepCommitRepo(db)
	}

	first := failedAttempt(run, "A", 1)
	_, err := repo.CommitRetryFailure(ctx, inv, 1, first, nil)
	require.NoError(t, err)
	assertRetryState(t, loadRetryStateValue(t, repo, inv), 1, true, nil, 0, first.ID)
	restart()
	assertRetryState(t, loadRetryStateValue(t, repo, inv), 1, true, nil, 0, first.ID)

	require.NoError(t, repo.ReopenRetryBudget(ctx, inv, 2))
	reopened := loadRetryStateValue(t, repo, inv)
	assertRetryState(t, reopened, 2, false, intPtr(3), 1, first.ID)
	assert.Nil(t, reopened.Progress.RetryNotBefore)
	assert.Equal(t, 1, executionCount(t, db, run))
	assert.Equal(t, map[int]string{1: first.ID.String()}, failureReceipts(t, db, inv))

	restart() // the manual attempt is running and has no outcome yet
	again, err := NewInvocationRepo(db).Begin(ctx, run, "A")
	require.NoError(t, err)
	require.Equal(t, inv, again.ID)
	assert.Equal(t, reopened, loadRetryStateValue(t, repo, again.ID))

	retryAt := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	second := failedAttempt(run, "A", 2)
	_, err = repo.CommitRetryFailure(ctx, inv, 2, second, &retryAt)
	require.NoError(t, err)
	restart()
	waiting := loadRetryStateValue(t, repo, inv)
	assertRetryState(t, waiting, 3, false, intPtr(3), 1, second.ID)
	require.NotNil(t, waiting.Progress.RetryNotBefore)
	assert.True(t, retryAt.Equal(*waiting.Progress.RetryNotBefore))

	replay, err := repo.CommitRetryFailure(ctx, inv, 1, first, nil)
	require.NoError(t, err)
	assert.Equal(t, waiting.Progress, replay)
	assert.Equal(t, waiting, loadRetryStateValue(t, repo, inv))
	assert.Equal(t, 2, executionCount(t, db, run))
	assert.Equal(t, map[int]string{1: first.ID.String(), 2: second.ID.String()}, failureReceipts(t, db, inv))

	third := failedAttempt(run, "A", 3)
	_, err = repo.CommitRetryFailure(ctx, inv, 3, third, nil)
	require.NoError(t, err)
	exhausted := loadRetryStateValue(t, repo, inv)
	assertRetryState(t, exhausted, 3, true, intPtr(3), 1, third.ID)
	assert.Nil(t, exhausted.Progress.RetryNotBefore)

	require.NoError(t, repo.ReopenRetryBudget(ctx, inv, 2))
	restart()
	assertRetryState(t, loadRetryStateValue(t, repo, inv), 4, false, intPtr(5), 2, third.ID)
	assert.Equal(t, map[int]string{1: first.ID.String(), 2: second.ID.String(), 3: third.ID.String()},
		failureReceipts(t, db, inv))
	assert.Equal(t, 3, executionCount(t, db, run))
}

func TestRetryProgress_ReopenAtomicityAndConflicts(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t).DB
	repo := NewStepCommitRepo(db)
	fail := func(run, inv uuid.UUID, attempt int, retryAt *time.Time) *instance.NodeExecution {
		t.Helper()
		x := failedAttempt(run, "A", attempt)
		_, err := repo.CommitRetryFailure(ctx, inv, attempt, x, retryAt)
		require.NoError(t, err)
		return x
	}
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	runA, invA := seedOpenInvocation(t, db)
	runB, invB := seedOpenInvocation(t, db)

	assert.Equal(t, retryState{Progress: engine.RetryProgress{InvocationID: invA, Attempt: 1}},
		loadRetryStateValue(t, repo, invA), "no journal yet")
	require.ErrorIs(t, repo.ReopenRetryBudget(ctx, invA, 1), engine.ErrRetryProgressConflict)
	_, _, _, err := repo.LoadRetryState(ctx, uuid.New())
	require.ErrorIs(t, err, engine.ErrInvocationNotFound)
	require.ErrorIs(t, repo.ReopenRetryBudget(ctx, uuid.New(), 1), engine.ErrInvocationNotFound)

	fail(runA, invA, 1, &at)
	fail(runA, invA, 2, nil)
	onlyB := fail(runB, invB, 1, nil)
	beforeB, receiptsB := loadRetryStateValue(t, repo, invB), failureReceipts(t, db, invB)

	require.NoError(t, repo.ReopenRetryBudget(ctx, invA, 2))
	a := loadRetryStateValue(t, repo, invA)
	assert.Equal(t, 3, a.Progress.Attempt)
	assert.Equal(t, intPtr(4), a.Budget)
	assert.Equal(t, 1, a.Reopened)
	assert.Equal(t, beforeB, loadRetryStateValue(t, repo, invB))
	assert.Equal(t, receiptsB, failureReceipts(t, db, invB))

	_, err = db.Exec(`CREATE TRIGGER refuse_reopen BEFORE UPDATE ON node_retry_progress
		WHEN NEW.reopened > OLD.reopened BEGIN SELECT RAISE(ABORT,'injected'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, repo.ReopenRetryBudget(ctx, invB, 2), "injected")
	assert.Equal(t, beforeB, loadRetryStateValue(t, repo, invB))
	assert.Equal(t, receiptsB, failureReceipts(t, db, invB))
	_, err = db.Exec(`DROP TRIGGER refuse_reopen`)
	require.NoError(t, err)
	require.NoError(t, repo.ReopenRetryBudget(ctx, invB, 2))

	liveB := loadRetryStateValue(t, repo, invB)
	for _, n := range []int{0, -1, 2} {
		require.ErrorIs(t, repo.ReopenRetryBudget(ctx, invB, n), engine.ErrRetryProgressConflict, "live budget, n=%d", n)
	}
	assert.Equal(t, liveB, loadRetryStateValue(t, repo, invB))

	_, err = db.Exec(`CREATE TRIGGER refuse_failure BEFORE UPDATE ON node_retry_progress
		BEGIN SELECT RAISE(ABORT,'injected'); END`)
	require.NoError(t, err)
	next := failedAttempt(runB, "A", 2)
	_, err = repo.CommitRetryFailure(ctx, invB, 2, next, &at)
	require.ErrorContains(t, err, "injected")
	assert.Equal(t, liveB, loadRetryStateValue(t, repo, invB))
	assert.Equal(t, 1, executionCount(t, db, runB))
	assert.Equal(t, receiptsB, failureReceipts(t, db, invB))
	_, err = db.Exec(`DROP TRIGGER refuse_failure`)
	require.NoError(t, err)
	p, err := repo.CommitRetryFailure(ctx, invB, 2, next, &at)
	require.NoError(t, err)

	again, err := repo.CommitRetryFailure(ctx, invB, 2, next, &at)
	require.NoError(t, err)
	assert.Equal(t, p, again)
	_, err = repo.CommitRetryFailure(ctx, invB, 1, onlyB, nil)
	require.NoError(t, err)
	_, err = repo.CommitRetryFailure(ctx, invB, 2, next, nil)
	require.ErrorIs(t, err, engine.ErrRetryProgressConflict)
	_, err = repo.CommitRetryFailure(ctx, invB, 1, failedAttempt(runB, "A", 1), nil)
	require.ErrorIs(t, err, engine.ErrRetryProgressConflict)
	assert.Equal(t, 2, executionCount(t, db, runB))

	for _, n := range []int{0, -3} {
		fail2 := loadRetryStateValue(t, repo, invB)
		if !fail2.Progress.Exhausted {
			fail(runB, invB, 3, nil)
			fail2 = loadRetryStateValue(t, repo, invB)
		}
		require.ErrorIs(t, repo.ReopenRetryBudget(ctx, invB, n), engine.ErrRetryProgressConflict, "exhausted, n=%d", n)
		assert.Equal(t, fail2, loadRetryStateValue(t, repo, invB))
	}

	require.NoError(t, NewInvocationRepo(db).Commit(ctx, invB))
	committed := loadRetryStateValue(t, repo, invB)
	require.ErrorIs(t, repo.ReopenRetryBudget(ctx, invB, 1), engine.ErrRetryProgressConflict)
	assert.Equal(t, committed, loadRetryStateValue(t, repo, invB))

	runC, invC := seedOpenInvocation(t, db)
	fail(runC, invC, 1, nil)
	receiptsC := failureReceipts(t, db, invC)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = repo.ReopenRetryBudget(ctx, invC, 2)
		}()
	}
	wg.Wait()
	if errs[0] != nil {
		errs[0], errs[1] = errs[1], errs[0]
	}
	require.NoError(t, errs[0])
	require.ErrorIs(t, errs[1], engine.ErrRetryProgressConflict)
	c := loadRetryStateValue(t, repo, invC)
	assert.Equal(t, 2, c.Progress.Attempt)
	assert.Equal(t, intPtr(3), c.Budget)
	assert.Equal(t, 1, c.Reopened)
	assert.Equal(t, receiptsC, failureReceipts(t, db, invC))
}

func TestRetryProgress_NextAttemptByInvocation(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	clock := func() time.Time { return at }
	path := filepath.Join(t.TempDir(), "arbitron.db")
	var db *sql.DB
	var repo *StepCommitRepo
	var invocations *InvocationRepo
	open := func() {
		db = openStepDB(t, path)
		repo, invocations = NewStepCommitRepo(db), NewInvocationRepo(db)
		repo.now, invocations.now = clock, clock
	}
	open()
	t.Cleanup(func() { _ = db.Close() })

	// seedOpenInvocation uses the wall clock, so visit 1 is begun here instead.
	owner, err := NewUserRepo(db).GetDefaultUser(ctx)
	require.NoError(t, err)
	inst := newTestInstance(t, owner)
	start := "A"
	inst.CurrentNodeID = &start
	require.NoError(t, NewInstanceRepo(db).Create(ctx, inst))
	run := inst.ID
	visit1, err := invocations.Begin(ctx, run, "A")
	require.NoError(t, err)

	execution := func(attempt int, status instance.NodeExecutionStatus) *instance.NodeExecution {
		x := failedAttempt(run, "A", attempt)
		x.Status, x.StartedAt, x.CompletedAt = status, at, &at
		if status == instance.NodeStatusSucceeded {
			x.Error = nil
		}
		return x
	}
	next := func(inv uuid.UUID) int {
		t.Helper()
		n, err := repo.NextRetryAttempt(ctx, inv)
		require.NoError(t, err)
		return n
	}

	assert.Equal(t, 1, next(visit1.ID), "no failure journal")
	_, err = repo.CommitRetryFailure(ctx, visit1.ID, 1, execution(1, instance.NodeStatusFailed), nil)
	require.NoError(t, err)
	assert.Equal(t, 2, next(visit1.ID), "exhausted")
	require.NoError(t, repo.ReopenRetryBudget(ctx, visit1.ID, 1))
	assert.Equal(t, 2, next(visit1.ID), "reopened")

	success := execution(2, instance.NodeStatusSucceeded)
	require.NoError(t, repo.CommitStep(ctx, engine.StepCommit{Mode: engine.StepCommitAdvance,
		RunID: run, InvocationID: visit1.ID, NodeID: "A", Execution: success,
		Variables: map[string]any{}, NextNodeID: "A"}))

	visit2, err := invocations.Begin(ctx, run, "A")
	require.NoError(t, err)
	require.NotEqual(t, visit1.ID, visit2.ID)
	assert.Equal(t, 1, next(visit2.ID), "a new visit starts at attempt 1")
	failure := execution(1, instance.NodeStatusFailed)
	_, err = repo.CommitRetryFailure(ctx, visit2.ID, 1, failure, nil)
	require.NoError(t, err)

	// Both outcomes landed in one second; only the invocation tells them apart.
	var successID string
	require.NoError(t, db.QueryRow(`SELECT execution_id FROM step_commits WHERE invocation_id = ?`,
		visit1.ID.String()).Scan(&successID))
	assert.Equal(t, success.ID.String(), successID)
	assert.Equal(t, failure.ID.String(), failureReceipts(t, db, visit2.ID)[1])
	execs, err := NewNodeExecutionRepo(db).ListByInstance(ctx, run)
	require.NoError(t, err)
	matched := 0
	for _, x := range execs {
		if x.ID == success.ID || x.ID == failure.ID {
			matched++
			assert.True(t, at.Equal(x.StartedAt), "started")
			require.NotNil(t, x.CompletedAt)
			assert.True(t, at.Equal(*x.CompletedAt), "completed")
		}
	}
	assert.Equal(t, 2, matched)

	require.NoError(t, db.Close())
	open()
	again, err := invocations.Begin(ctx, run, "A")
	require.NoError(t, err)
	require.Equal(t, visit2.ID, again.ID)
	committed1, err := invocations.Get(ctx, visit1.ID)
	require.NoError(t, err)
	require.NotNil(t, committed1.CommittedAt)
	state1, receipts1 := loadRetryStateValue(t, repo, visit1.ID), failureReceipts(t, db, visit1.ID)

	assert.Equal(t, 2, next(visit2.ID))
	require.NoError(t, repo.ReopenRetryBudget(ctx, visit2.ID, 1))
	assertRetryState(t, loadRetryStateValue(t, repo, visit2.ID), 2, false, intPtr(2), 1, failure.ID)
	assert.Equal(t, 2, next(visit2.ID), "not 3")

	after1, err := invocations.Get(ctx, visit1.ID)
	require.NoError(t, err)
	assert.Equal(t, committed1, after1)
	assert.Equal(t, state1, loadRetryStateValue(t, repo, visit1.ID))
	assert.Equal(t, receipts1, failureReceipts(t, db, visit1.ID))
	assert.Len(t, receipts1, 1)
	assert.Equal(t, map[int]string{1: failure.ID.String()}, failureReceipts(t, db, visit2.ID))

	_, err = repo.CommitRetryFailure(ctx, visit2.ID, 2, execution(2, instance.NodeStatusFailed), &at)
	require.NoError(t, err)
	require.NotNil(t, loadRetryStateValue(t, repo, visit2.ID).Progress.RetryNotBefore)
	assert.Equal(t, 3, next(visit2.ID), "a pending deadline keeps its persisted attempt")

	_, err = repo.NextRetryAttempt(ctx, uuid.New())
	require.ErrorIs(t, err, engine.ErrInvocationNotFound)
}
