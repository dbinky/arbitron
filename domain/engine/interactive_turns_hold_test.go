package engine_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/engine"
)

// The accept-then-run and synchronous sends (the arb CLI's turns) are sends:
// a held server refuses them exactly as it refuses a websocket HandleMessage,
// and an admitted detached turn is listed in the hold report until it ends.

func TestAcceptMessage_RefusedWhileHeld(t *testing.T) {
	f := newTurnFixture(t, true, true)
	seam := conversationHandlerSeam(t, f.handler)
	seam.SetMaintenanceHold(&scriptedHold{fallback: true})

	_, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
	require.Error(t, err)
	assert.True(t, errors.Is(err, engine.ErrMaintenanceHold), "accept refused by the hold, got %v", err)
	assert.Empty(t, f.llm.getCapturedReqs(), "the provider is never called")
	assert.Empty(t, seam.ActiveTurns(), "a refused accept registers no turn")
}

func TestSendMessageSync_RefusedWhileHeld(t *testing.T) {
	f := newTurnFixture(t, true, true)
	seam := conversationHandlerSeam(t, f.handler)
	seam.SetMaintenanceHold(&scriptedHold{fallback: true})

	_, err := f.svc.SendMessageSync(convoCtx(), f.instanceID, "hello")
	require.Error(t, err)
	assert.True(t, errors.Is(err, engine.ErrMaintenanceHold), "sync send refused by the hold, got %v", err)
	assert.Empty(t, f.llm.getCapturedReqs(), "the provider is never called")
	assert.Empty(t, seam.ActiveTurns(), "a refused sync send registers no turn")
}

func TestAcceptMessage_DetachedTurnListedUntilItEnds(t *testing.T) {
	f := newTurnFixture(t, true, true)
	seam := conversationHandlerSeam(t, f.handler)
	seam.SetMaintenanceHold(&scriptedHold{fallback: false})
	entered, release := make(chan struct{}, 1), make(chan struct{})
	f.llm.streamCallFn = blockingStream(entered, release, "done")

	_, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
	require.NoError(t, err)
	<-entered
	assert.Equal(t, f.instanceID, singleTurn(t, seam.ActiveTurns()), "the detached turn is reported while it runs")

	close(release)
	require.Eventually(t, func() bool { return len(seam.ActiveTurns()) == 0 }, 5*time.Second, 10*time.Millisecond,
		"the detached turn is released when it ends")
}

func TestClassifyTurnFailure_MaintenanceHold(t *testing.T) {
	code, msg := engine.ClassifyTurnFailure(fmt.Errorf("conversation: %w", engine.ErrMaintenanceHold))
	assert.Equal(t, "MAINTENANCE_HOLD", code)
	assert.Equal(t, engine.TurnCodeMaintenanceHold, code)
	assert.Equal(t, "The server is held for maintenance; try again after it is released.", msg)
}

func singleTurn(t *testing.T, turns []uuid.UUID) uuid.UUID {
	t.Helper()
	require.Len(t, turns, 1)
	return turns[0]
}
