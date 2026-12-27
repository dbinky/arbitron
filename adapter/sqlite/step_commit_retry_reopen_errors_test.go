package sqlite

import (
	"context"
	"math"
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// exhaustedInvocation returns a store holding one invocation exhausted at attempt 1.
func exhaustedInvocation(t *testing.T) (*StepCommitRepo, uuid.UUID, uuid.UUID) {
	t.Helper()
	db := setupTestDB(t).DB
	run, inv := seedOpenInvocation(t, db)
	repo := NewStepCommitRepo(db)
	_, err := repo.CommitRetryFailure(context.Background(), inv, 1, failedAttempt(run, "A", 1), nil)
	require.NoError(t, err)
	return repo, run, inv
}

// A sum past the integer range would be stored as a REAL, which no later read
// could accept.
func TestRetryProgress_ReopenBudgetOverflowWritesNothing(t *testing.T) {
	ctx := context.Background()
	repo, _, inv := exhaustedInvocation(t)
	before := loadRetryStateValue(t, repo, inv)

	require.ErrorIs(t, repo.ReopenRetryBudget(ctx, inv, math.MaxInt), engine.ErrRetryProgressConflict)
	assert.Equal(t, before, loadRetryStateValue(t, repo, inv))

	require.NoError(t, repo.ReopenRetryBudget(ctx, inv, math.MaxInt-1), "the largest budget that fits")
	assert.Equal(t, intPtr(math.MaxInt), loadRetryStateValue(t, repo, inv).Budget)
}

func TestRetryProgress_ReopenOverflowOfAStoredBudget(t *testing.T) {
	ctx := context.Background()
	repo, _, inv := exhaustedInvocation(t)
	_, err := repo.db.Exec(`UPDATE node_retry_progress SET budget = ?`, int64(math.MaxInt64-1))
	require.NoError(t, err)
	before := loadRetryStateValue(t, repo, inv)

	require.ErrorIs(t, repo.ReopenRetryBudget(ctx, inv, 2), engine.ErrRetryProgressConflict)
	assert.Equal(t, before, loadRetryStateValue(t, repo, inv))
}

func TestRetryProgress_UnreadableJournalIsAnError(t *testing.T) {
	for name, tc := range map[string]struct{ corrupt, want string }{
		"deadline":       {`UPDATE node_retry_progress SET retry_not_before = 'soon'`, "soon"},
		"budget":         {`UPDATE node_retry_progress SET budget = 'many'`, "retry budget"},
		"execution id":   {`UPDATE node_retry_progress SET last_execution_id = 'nope'`, "nope"},
		"lost execution": {`UPDATE node_retry_progress SET last_execution_id = '00000000-0000-0000-0000-000000000001'`, "00000000-0000-0000-0000-000000000001"},
	} {
		t.Run(name, func(t *testing.T) {
			repo, _, inv := exhaustedInvocation(t)
			_, err := repo.db.Exec(`PRAGMA foreign_keys=OFF`)
			require.NoError(t, err)
			_, err = repo.db.Exec(tc.corrupt)
			require.NoError(t, err)

			p, budget, reopened, err := repo.LoadRetryState(context.Background(), inv)
			require.ErrorContains(t, err, tc.want)
			assert.Equal(t, engine.RetryProgress{}, p)
			assert.Nil(t, budget)
			assert.Zero(t, reopened)
		})
	}
}

// An update the database skips without an error must not look like a reopen.
func TestRetryProgress_ReopenSkippedUpdateIsAConflict(t *testing.T) {
	repo, _, inv := exhaustedInvocation(t)
	before := loadRetryStateValue(t, repo, inv)
	_, err := repo.db.Exec(`CREATE TRIGGER skip_reopen BEFORE UPDATE ON node_retry_progress
		BEGIN SELECT RAISE(IGNORE); END`)
	require.NoError(t, err)

	require.ErrorIs(t, repo.ReopenRetryBudget(context.Background(), inv, 1), engine.ErrRetryProgressConflict)
	assert.Equal(t, before, loadRetryStateValue(t, repo, inv))
}

// A failing database is reported as itself, never as a missing invocation, a
// conflict or a first attempt.
func TestRetryProgress_DatabaseFailureIsReported(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	repo, _, inv := exhaustedInvocation(t)
	before := loadRetryStateValue(t, repo, inv)

	check := func(err error) {
		t.Helper()
		require.Error(t, err)
		assert.NotErrorIs(t, err, engine.ErrInvocationNotFound)
		assert.NotErrorIs(t, err, engine.ErrRetryProgressConflict)
	}
	_, _, _, err := repo.LoadRetryState(cancelled, inv)
	check(err)
	n, err := repo.NextRetryAttempt(cancelled, inv)
	check(err)
	assert.Zero(t, n)
	check(repo.ReopenRetryBudget(cancelled, inv, 1))
	assert.Equal(t, before, loadRetryStateValue(t, repo, inv))

	require.NoError(t, repo.db.Close())
	_, err = repo.NextRetryAttempt(context.Background(), inv)
	check(err)
	check(repo.ReopenRetryBudget(context.Background(), inv, 1))
}
