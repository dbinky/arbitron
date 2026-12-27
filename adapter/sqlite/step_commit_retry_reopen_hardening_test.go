package sqlite

import (
	"context"
	"math"
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Reopen must reject a journal whose budget column holds a type the loader
// refuses, instead of letting SQLite coerce it into a new budget.
func TestRetryProgress_ReopenRejectsCorruptBudgetType(t *testing.T) {
	ctx := context.Background()
	for name, set := range map[string]string{
		"text": `UPDATE node_retry_progress SET budget = 'many' WHERE invocation_id = ?`,
		"real": `UPDATE node_retry_progress SET budget = 3.5 WHERE invocation_id = ?`,
	} {
		t.Run(name, func(t *testing.T) {
			repo, _, inv := exhaustedInvocation(t)
			_, err := repo.db.Exec(set, inv.String())
			require.NoError(t, err)
			progressQ := `SELECT invocation_id, attempt, retry_not_before, exhausted, last_execution_id, budget, reopened
				FROM node_retry_progress WHERE invocation_id = '` + inv.String() + `'`
			before := rowsOf(t, repo.db, progressQ)

			err = repo.ReopenRetryBudget(ctx, inv, 1)
			require.ErrorContains(t, err, "retry budget")
			assert.Equal(t, before, rowsOf(t, repo.db, progressQ))
		})
	}
}

// When the budget is still NULL its base is the exhausted attempt, so the
// attempt itself must be checked for overflow too.
func TestRetryProgress_ReopenAttemptBoundaryOverflowUsesAttemptWhenBudgetNull(t *testing.T) {
	ctx := context.Background()
	repo, _, inv := exhaustedInvocation(t)
	_, err := repo.db.Exec(`UPDATE node_retry_progress SET attempt = ?, budget = NULL WHERE invocation_id = ?`,
		int64(math.MaxInt64-1), inv.String())
	require.NoError(t, err)
	progressQ := `SELECT invocation_id, attempt, retry_not_before, exhausted, last_execution_id, budget, reopened
		FROM node_retry_progress WHERE invocation_id = '` + inv.String() + `'`
	before := rowsOf(t, repo.db, progressQ)

	require.ErrorIs(t, repo.ReopenRetryBudget(ctx, inv, 2), engine.ErrRetryProgressConflict)
	assert.Equal(t, before, rowsOf(t, repo.db, progressQ))

	require.NoError(t, repo.ReopenRetryBudget(ctx, inv, 1), "the largest budget that fits from the exhausted attempt")
	state := loadRetryStateValue(t, repo, inv)
	assert.Equal(t, math.MaxInt, state.Progress.Attempt)
	assert.Equal(t, intPtr(math.MaxInt), state.Budget)
	assert.Equal(t, 1, state.Reopened)
	assert.False(t, state.Progress.Exhausted)
}

func TestRetryProgress_ReopenRejectsExtremeNonPositiveIncrement(t *testing.T) {
	ctx := context.Background()
	repo, _, inv := exhaustedInvocation(t)
	before := loadRetryStateValue(t, repo, inv)

	require.ErrorIs(t, repo.ReopenRetryBudget(ctx, inv, math.MinInt), engine.ErrRetryProgressConflict)
	assert.Equal(t, before, loadRetryStateValue(t, repo, inv))
}

func TestRetryProgress_ReopenClearsStaleDeadline(t *testing.T) {
	ctx := context.Background()
	repo, _, inv := exhaustedInvocation(t)
	_, err := repo.db.Exec(`UPDATE node_retry_progress SET retry_not_before = '2030-01-02T03:04:05Z' WHERE invocation_id = ?`,
		inv.String())
	require.NoError(t, err)
	require.NotNil(t, loadRetryStateValue(t, repo, inv).Progress.RetryNotBefore)

	require.NoError(t, repo.ReopenRetryBudget(ctx, inv, 1))
	state := loadRetryStateValue(t, repo, inv)
	assert.Equal(t, 2, state.Progress.Attempt)
	assert.Nil(t, state.Progress.RetryNotBefore)
	assert.False(t, state.Progress.Exhausted)
	assert.Equal(t, intPtr(2), state.Budget)
	assert.Equal(t, 1, state.Reopened)
}

// A failure while taking the write lock must leave the exhausted journal and
// its receipt untouched and be reported as itself.
func TestRetryProgress_ReopenLockFailureWritesNothing(t *testing.T) {
	ctx := context.Background()
	repo, _, inv := exhaustedInvocation(t)
	before, receipts := loadRetryStateValue(t, repo, inv), failureReceipts(t, repo.db, inv)
	_, err := repo.db.Exec(`CREATE TRIGGER refuse_reopen_lock BEFORE UPDATE ON node_invocations
		BEGIN SELECT RAISE(ABORT,'injected lock'); END`)
	require.NoError(t, err)

	err = repo.ReopenRetryBudget(ctx, inv, 1)
	require.ErrorContains(t, err, "injected lock")
	assert.NotErrorIs(t, err, engine.ErrInvocationNotFound)
	assert.NotErrorIs(t, err, engine.ErrRetryProgressConflict)
	assert.Equal(t, before, loadRetryStateValue(t, repo, inv))
	assert.Equal(t, receipts, failureReceipts(t, repo.db, inv))

	_, err = repo.db.Exec(`DROP TRIGGER refuse_reopen_lock`)
	require.NoError(t, err)
	require.NoError(t, repo.ReopenRetryBudget(ctx, inv, 1))
}

func TestRetryProgress_LoadRetryProgressKeepsLegacyContract(t *testing.T) {
	ctx := context.Background()
	repo, _, inv := exhaustedInvocation(t)
	p, err := repo.LoadRetryProgress(ctx, inv)
	require.NoError(t, err)
	assert.Equal(t, 1, p.Attempt)
	assert.True(t, p.Exhausted)
	require.NotNil(t, p.LastExecution)

	_, err = repo.LoadRetryProgress(ctx, uuid.New())
	require.ErrorIs(t, err, engine.ErrInvocationNotFound)

	_, err = repo.db.Exec(`UPDATE node_retry_progress SET budget = 'many' WHERE invocation_id = ?`, inv.String())
	require.NoError(t, err)
	_, err = repo.LoadRetryProgress(ctx, inv)
	require.ErrorContains(t, err, "retry budget")
}

func TestRetryProgress_LoadRetryStateRejectsMalformedInvocationRunID(t *testing.T) {
	ctx := context.Background()
	repo, _, inv := exhaustedInvocation(t)
	_, err := repo.db.Exec(`PRAGMA foreign_keys=OFF`)
	require.NoError(t, err)
	_, err = repo.db.Exec(`UPDATE node_invocations SET run_id = 'not-a-uuid' WHERE id = ?`, inv.String())
	require.NoError(t, err)

	p, budget, reopened, err := repo.LoadRetryState(ctx, inv)
	require.ErrorContains(t, err, "not-a-uuid")
	assert.Equal(t, engine.RetryProgress{}, p)
	assert.Nil(t, budget)
	assert.Zero(t, reopened)
}

func TestRetryProgress_CommitRetryFailureRejectsBadInput(t *testing.T) {
	ctx := context.Background()
	bad := map[string]struct {
		call     func(*StepCommitRepo, uuid.UUID, uuid.UUID) error
		conflict bool
	}{
		"nil execution": {
			call: func(r *StepCommitRepo, _, inv uuid.UUID) error {
				_, err := r.CommitRetryFailure(ctx, inv, 1, nil, nil)
				return err
			},
			conflict: true,
		},
		"nil execution ID": {
			call: func(r *StepCommitRepo, run, inv uuid.UUID) error {
				x := failedAttempt(run, "A", 1)
				x.ID = uuid.Nil
				_, err := r.CommitRetryFailure(ctx, inv, 1, x, nil)
				return err
			},
			conflict: true,
		},
		"zero attempt": {
			call: func(r *StepCommitRepo, run, inv uuid.UUID) error {
				_, err := r.CommitRetryFailure(ctx, inv, 0, failedAttempt(run, "A", 0), nil)
				return err
			},
			conflict: true,
		},
		"negative attempt": {
			call: func(r *StepCommitRepo, run, inv uuid.UUID) error {
				_, err := r.CommitRetryFailure(ctx, inv, -1, failedAttempt(run, "A", -1), nil)
				return err
			},
			conflict: true,
		},
		"attempt mismatch": {
			call: func(r *StepCommitRepo, run, inv uuid.UUID) error {
				_, err := r.CommitRetryFailure(ctx, inv, 1, failedAttempt(run, "A", 2), nil)
				return err
			},
			conflict: true,
		},
		"non-failed status": {
			call: func(r *StepCommitRepo, run, inv uuid.UUID) error {
				x := failedAttempt(run, "A", 1)
				x.Status = instance.NodeStatusSucceeded
				_, err := r.CommitRetryFailure(ctx, inv, 1, x, nil)
				return err
			},
			conflict: true,
		},
		"unhashable payload": {
			call: func(r *StepCommitRepo, run, inv uuid.UUID) error {
				x := failedAttempt(run, "A", 1)
				x.Error = map[string]any{"bad": make(chan int)}
				_, err := r.CommitRetryFailure(ctx, inv, 1, x, nil)
				return err
			},
		},
	}
	for name, tc := range bad {
		t.Run(name, func(t *testing.T) {
			db := setupTestDB(t).DB
			run, inv := seedOpenInvocation(t, db)
			repo := NewStepCommitRepo(db)

			err := tc.call(repo, run, inv)
			require.Error(t, err)
			if tc.conflict {
				assert.ErrorIs(t, err, engine.ErrRetryProgressConflict)
			} else {
				assert.NotErrorIs(t, err, engine.ErrRetryProgressConflict)
			}
			p, loadErr := repo.LoadRetryProgress(ctx, inv)
			require.NoError(t, loadErr)
			assert.Equal(t, engine.RetryProgress{InvocationID: inv, Attempt: 1}, p)
			assert.Zero(t, executionCount(t, db, run))
			assert.Empty(t, failureReceipts(t, db, inv))
		})
	}
}

func TestRetryProgress_CommitRetryFailureRejectsCommittedInvocation(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t).DB
	run, inv := seedOpenInvocation(t, db)
	repo := NewStepCommitRepo(db)
	require.NoError(t, NewInvocationRepo(db).Commit(ctx, inv))

	_, err := repo.CommitRetryFailure(ctx, inv, 1, failedAttempt(run, "A", 1), nil)
	require.ErrorIs(t, err, engine.ErrRetryProgressConflict)
	assert.Zero(t, executionCount(t, db, run))
	assert.Empty(t, failureReceipts(t, db, inv))
	assert.Zero(t, countRows(t, db, `SELECT COUNT(*) FROM node_retry_progress WHERE invocation_id = ?`, inv.String()))
}
