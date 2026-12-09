package engine

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An interrupt that lands between the claim and the cancel being attached is
// applied on attach; an interrupt after attach cancels immediately.
func TestConversationHandler_InterruptTurn_BeforeAndAfterAttach(t *testing.T) {
	h := &conversationHandler{}
	id := uuid.New()
	h.InterruptTurn(id) // no turn in flight: no-op

	h.turnInProgress = map[uuid.UUID]*turnSlot{id: {}}
	h.InterruptTurn(id)
	early, cancelEarly := context.WithCancel(context.Background())
	defer cancelEarly()
	h.attachTurn(id, cancelEarly)
	assert.ErrorIs(t, early.Err(), context.Canceled, "interrupt before attach was lost")
	delete(h.turnInProgress, id)

	h.turnInProgress = map[uuid.UUID]*turnSlot{id: {}}
	late, cancelLate := context.WithCancel(context.Background())
	defer cancelLate()
	h.attachTurn(id, cancelLate)
	require.NoError(t, late.Err())
	h.InterruptTurn(id)
	assert.ErrorIs(t, late.Err(), context.Canceled)
}
