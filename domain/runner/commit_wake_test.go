package runner_test

import (
	"context"
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func woken(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// A deferred step completion frees its slot inside the durable commit, so a
// successful commit that carries receipts must wake slot waiters (design P1
// T8: the ninth step starts as soon as any slot frees).
func TestWakeOnCommit_SuccessfulCommitWithReceiptsWakesWaiters(t *testing.T) {
	inner, n := &lcCommitter{}, runner.NewPoolNotifier()
	wake, stop := n.Subscribe()
	defer stop()
	c, err := runner.NewWakeOnCommit(inner, n)
	require.NoError(t, err)
	commit := engine.StepCommit{RunID: uuid.New(), Completions: []engine.StepCompletion{{JobFence: engine.JobFenceRef{JobID: uuid.New()}}}}
	require.NoError(t, c.CommitStep(context.Background(), commit))
	require.Len(t, inner.commits, 1)
	assert.Equal(t, commit, inner.commits[0], "the commit reaches the inner committer unchanged")
	assert.True(t, woken(wake), "a committed receipt freed a slot: waiters are woken")
}

func TestWakeOnCommit_FailedOrReceiptlessCommitDoesNotWake(t *testing.T) {
	n := runner.NewPoolNotifier()
	wake, stop := n.Subscribe()
	defer stop()

	failing, err := runner.NewWakeOnCommit(&lcCommitter{err: engine.ErrStepPersistence}, n)
	require.NoError(t, err)
	err = failing.CommitStep(context.Background(), engine.StepCommit{Completions: []engine.StepCompletion{{}}})
	require.ErrorIs(t, err, engine.ErrStepPersistence)
	assert.False(t, woken(wake), "a failed commit freed nothing; its release wakes waiters itself")

	plain, err := runner.NewWakeOnCommit(&lcCommitter{}, n)
	require.NoError(t, err)
	require.NoError(t, plain.CommitStep(context.Background(), engine.StepCommit{}))
	assert.False(t, woken(wake), "a commit without receipts held no slot")

	_, err = runner.NewWakeOnCommit(nil, n)
	require.Error(t, err)
	_, err = runner.NewWakeOnCommit(&lcCommitter{}, nil)
	require.Error(t, err)
}

// resultCommitter answers CommittedResult with a fixed, non-zero result and
// records the invocation it was asked about.
type resultCommitter struct {
	lcCommitter
	asked  uuid.UUID
	result *engine.StepCommit
}

func (r *resultCommitter) CommittedResult(_ context.Context, invocationID uuid.UUID) (*engine.StepCommit, bool, error) {
	r.asked = invocationID
	return r.result, true, engine.ErrStepPersistence
}

func TestWakeOnCommit_CommittedResultDelegates(t *testing.T) {
	inner := &resultCommitter{result: &engine.StepCommit{RunID: uuid.New()}}
	c, err := runner.NewWakeOnCommit(inner, runner.NewPoolNotifier())
	require.NoError(t, err)
	inv := uuid.New()
	got, ok, err := c.CommittedResult(context.Background(), inv)
	require.ErrorIs(t, err, engine.ErrStepPersistence, "the inner error is returned")
	assert.True(t, ok, "the inner found flag is returned")
	assert.Same(t, inner.result, got, "the inner result is returned")
	assert.Equal(t, inv, inner.asked, "the invocation id reaches the inner committer")
}
