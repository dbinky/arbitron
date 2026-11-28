package engine_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type nativeTurnFailure struct{}

func (*nativeTurnFailure) Error() string { return "native provider failed" }

func assertAcceptedError(t *testing.T, err, cause error, intent engine.TurnIntent, generation int64) {
	t.Helper()
	require.ErrorIs(t, err, cause, "transport metadata must preserve error classification")
	var native *nativeTurnFailure
	require.ErrorAs(t, err, &native)
	require.Same(t, cause, native)
	var identified interface {
		TurnIdentity() engine.InteractiveTurnIdentity
	}
	require.True(t, errors.As(fmt.Errorf("outer layer: %w", err), &identified), "accepted errors must carry identity across the return boundary")
	want := engine.TurnIdentityFromIntent(intent)
	want.Generation = generation
	require.NoError(t, want.Validate())
	assert.Equal(t, want, identified.TurnIdentity())
}

func TestConversationHandler_ErrorCarriesAcceptedTurnIdentity(t *testing.T) {
	for _, kind := range []string{"message", "message after recovery", "end"} {
		t.Run(kind, func(t *testing.T) {
			recovering := kind == "message after recovery"
			r := newRRHarness(t, nil, recovering)
			checkpoint := newCkFixture()
			intents := wiredHandler(t, r.h, checkpoint)
			cause := &nativeTurnFailure{}
			checkpoint.committer.err = cause
			var err error
			generation := int64(1)
			if kind == "end" {
				_, err = r.h.EndSession(convoCtx(), r.id)
			} else {
				if recovering {
					r.h.(turnLeaseSetter).SetTurnLeases(r.leases, time.Minute)
					generation = 2
				}
				calls := 0
				r.llm.streamCallFn = func(ctx context.Context, req engine.ChatRequest) (<-chan engine.ChatChunk, error) {
					calls++
					if recovering && calls == 1 {
						return interruptedThen(engine.MoveReasonExhausted, nil, "")(ctx, req)
					}
					return nil, cause
				}
				err = r.h.HandleMessage(convoCtx(), r.id, "the failed accepted turn")
			}
			require.Len(t, intents.persisted, 1)
			assertAcceptedError(t, err, cause, intents.persisted[0], generation)
			assert.Empty(t, checkpoint.committer.commits)
			assert.Empty(t, r.bus.eventsOfType(r.id, engine.EventTypeInteractiveEnded))
		})
	}
}

func TestConversationHandler_GroupErrorCarriesAcceptedTurnIdentity(t *testing.T) {
	for _, abandon := range []bool{false, true} {
		name := "end"
		if abandon {
			name = "abandon"
		}
		t.Run(name, func(t *testing.T) {
			g := newGroupConvoFixture(t, true, true)
			checkpoint := newCkFixture()
			intents := wiredHandler(t, g.handler, checkpoint)
			cause := &nativeTurnFailure{}
			checkpoint.committer.err = cause
			var err error
			if abandon {
				err = g.handler.AbandonSession(convoCtx(), g.parentID)
			} else {
				_, err = g.handler.EndSession(convoCtx(), g.parentID)
			}
			require.Len(t, intents.persisted, 1)
			assertAcceptedError(t, err, cause, intents.persisted[0], 1)
			assert.Empty(t, g.completer.all(), "failed commit cannot complete the gather")
			assert.True(t, engine.IsOpenGroupResolutionSession(g.exec(g.sessionRow).LLMConversation))
		})
	}
}

func TestConversationHandler_PreAcceptanceErrorHasNoTurnIdentity(t *testing.T) {
	r := newRRHarness(t, nil, false)
	// A caller-supplied/preceding identity must not be attributed to a rejected operation.
	ctx := engine.ContextWithTurnIdentity(convoCtx(), engine.InteractiveTurnIdentity{
		RunID: r.id, NodeID: "interact", InvocationID: uuid.New(), RequestID: uuid.New(), TurnIndex: 1, Generation: 1,
	})
	err := r.h.AbandonSession(ctx, r.id)
	require.ErrorIs(t, err, engine.ErrNotResolutionSession)
	var identified interface {
		TurnIdentity() engine.InteractiveTurnIdentity
	}
	assert.False(t, errors.As(err, &identified))
}
