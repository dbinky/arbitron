package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// G-6: pins for the surviving mutants in interactive_turns.go. Each test here
// fails if the named condition is negated or the constant is changed.

// ClassifyTurnFailure's nil guard (`err == nil`): nil is "no failure", and every
// non-nil error gets a code. Negating the guard swaps both answers.
func TestClassifyTurnFailure_NilGuardSeparatesSuccessFromFailure(t *testing.T) {
	code, msg := ClassifyTurnFailure(nil)
	assert.Empty(t, code, "nil is not a failure")
	assert.Empty(t, msg)

	for _, err := range []error{
		errors.New("database is locked"),
		&turnUpstreamError{err: errors.New("stream reset")},
		context.Canceled,
	} {
		code, msg := ClassifyTurnFailure(err)
		assert.NotEmpty(t, code, "a real failure must be classified: %v", err)
		assert.Equal(t, turnMsgDefault, msg)
	}
}

// The upstream branch and cancellation precedence: a provider failure is
// UPSTREAM_ERROR, but a provider failure that wraps a cancellation is an
// interruption, never an upstream failure.
func TestClassifyTurnFailure_UpstreamAndCancellationPrecedence(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code string
	}{
		{"upstream", &turnUpstreamError{err: errors.New("stream reset")}, turnCodeUpstream},
		{"wrapped upstream", fmt.Errorf("turn: %w", &turnUpstreamError{err: errors.New("bad json")}), turnCodeUpstream},
		{"upstream wrapping cancel", &turnUpstreamError{err: fmt.Errorf("read: %w", context.Canceled)}, turnCodeInterrupted},
		{"upstream wrapping deadline", &turnUpstreamError{err: context.DeadlineExceeded}, turnCodeInterrupted},
		{"plain storage error", errors.New("disk I/O error"), turnCodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, msg := ClassifyTurnFailure(tc.err)
			assert.Equal(t, tc.code, code)
			assert.Equal(t, turnMsgDefault, msg)
		})
	}
}

// interruptedCause (`cerr != nil && !errors.Is(err, cerr)`): with a live
// context the error is returned as is; with a cancelled context an error that
// does not already carry the cancellation gains it (so it classifies as
// TURN_INTERRUPTED, not UPSTREAM_ERROR) and keeps its original chain; an error
// that already carries it is returned unchanged.
func TestInterruptedCause_JoinsCancellationOnlyWhenMissing(t *testing.T) {
	upstream := &turnUpstreamError{err: errors.New("stream reset")}

	t.Run("live context returns the error itself", func(t *testing.T) {
		got := interruptedCause(context.Background(), upstream)
		assert.Same(t, upstream, got)
		code, _ := ClassifyTurnFailure(got)
		assert.Equal(t, turnCodeUpstream, code)
	})

	t.Run("cancelled context adds the cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		got := interruptedCause(ctx, upstream)
		assert.ErrorIs(t, got, context.Canceled)
		var u *turnUpstreamError
		assert.True(t, errors.As(got, &u), "the original chain is kept")
		code, _ := ClassifyTurnFailure(got)
		assert.Equal(t, turnCodeInterrupted, code, "an interrupted turn is never an upstream failure")
	})

	t.Run("deadline context adds the deadline", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		got := interruptedCause(ctx, upstream)
		assert.ErrorIs(t, got, context.DeadlineExceeded)
	})

	t.Run("error already carrying the cancellation is unchanged", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		already := fmt.Errorf("stream: %w", context.Canceled)
		assert.Same(t, already, interruptedCause(ctx, already))
	})
}

// turnStoreTimeout is the promised ten-second bound on outcome writes.
func TestTurnStoreTimeoutIsTenSeconds(t *testing.T) {
	assert.Equal(t, 10*time.Second, turnStoreTimeout)
}

// deadlineTurnStore records the deadline each outcome write receives.
type deadlineTurnStore struct {
	instance.InteractiveTurnRepository
	mu        sync.Mutex
	deadlines []time.Duration
	ctxErrs   []error
}

func (s *deadlineTurnStore) record(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if dl, ok := ctx.Deadline(); ok {
		s.deadlines = append(s.deadlines, time.Until(dl))
	} else {
		s.deadlines = append(s.deadlines, -1)
	}
	s.ctxErrs = append(s.ctxErrs, ctx.Err())
}

func (s *deadlineTurnStore) Complete(ctx context.Context, _ *instance.InteractiveTurn) error {
	s.record(ctx)
	return nil
}

func (s *deadlineTurnStore) Fail(ctx context.Context, _ uuid.UUID, _, _ string, _ time.Time) error {
	s.record(ctx)
	return nil
}

// Both outcome writes run on a context detached from the (here already
// cancelled) turn context and bounded by turnStoreTimeout.
func TestOutcomeWritesAreBoundedByTurnStoreTimeout(t *testing.T) {
	turnCtx, cancel := context.WithCancel(context.Background())
	cancel()
	store := &deadlineTurnStore{}
	turn := instance.InteractiveTurn{ID: uuid.New(), InstanceID: uuid.New(), Status: instance.TurnPending}

	_, err := completeTurn(turnCtx, store, turn, turnOutcome{reply: "r"})
	require.NoError(t, err)
	h := &conversationHandler{}
	_, err = h.failTurn(turnCtx, store, turn, turnTarget{}, context.Canceled, false)
	require.NoError(t, err)

	require.Len(t, store.deadlines, 2)
	for i, left := range store.deadlines {
		assert.NoError(t, store.ctxErrs[i], "the write must survive the turn's cancellation")
		assert.Greater(t, left, 9*time.Second, "write %d bound", i)
		assert.LessOrEqual(t, left, 10*time.Second, "write %d bound", i)
	}
}
