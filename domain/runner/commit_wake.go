package runner

import (
	"context"
	"errors"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/google/uuid"
)

// SlotWaker is told that a slot was freed (PoolNotifier satisfies it).
type SlotWaker interface{ Notify() }

// WakeOnCommit decorates the durable step committer. A deferred step
// completion (StepDispatcher.completeStep with a completion sink) does not
// complete its job: the durable CommitStep does, freeing the slot inside the
// commit transaction. Nothing in the dispatcher sees that moment, so after a
// successful commit that carries receipts this decorator wakes slot waiters,
// just as every dispatcher-side release does (design P1 T8). A failed commit
// is released through ReleaseCompletions, which wakes waiters itself.
type WakeOnCommit struct {
	inner engine.StepCommitter
	waker SlotWaker
}

var _ engine.StepCommitter = (*WakeOnCommit)(nil)

// NewWakeOnCommit wraps inner so committed receipts wake waker.
func NewWakeOnCommit(inner engine.StepCommitter, waker SlotWaker) (*WakeOnCommit, error) {
	if inner == nil || waker == nil {
		return nil, errors.New("runner: wake-on-commit needs a step committer and a waker")
	}
	return &WakeOnCommit{inner: inner, waker: waker}, nil
}

// CommitStep commits, then wakes waiters when the commit completed any job.
func (w *WakeOnCommit) CommitStep(ctx context.Context, c engine.StepCommit) error {
	if err := w.inner.CommitStep(ctx, c); err != nil {
		return err
	}
	if len(c.Completions) > 0 {
		w.waker.Notify()
	}
	return nil
}

// CommittedResult delegates to the inner committer.
func (w *WakeOnCommit) CommittedResult(ctx context.Context, invocationID uuid.UUID) (*engine.StepCommit, bool, error) {
	return w.inner.CommittedResult(ctx, invocationID)
}
