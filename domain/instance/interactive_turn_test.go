package instance_test

import (
	"errors"
	"testing"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/stretchr/testify/assert"
)

// The status strings are the REST/MCP wire values of InteractiveTurnResult.status.
func TestTurnStatusWireValues(t *testing.T) {
	assert.Equal(t, instance.TurnStatus("pending"), instance.TurnPending)
	assert.Equal(t, instance.TurnStatus("completed"), instance.TurnCompleted)
	assert.Equal(t, instance.TurnStatus("failed"), instance.TurnFailed)
}

// ErrTurnNotFound must not be confused with an unknown/invisible instance.
func TestErrTurnNotFoundIsDistinctFromInstanceNotFound(t *testing.T) {
	assert.False(t, errors.Is(instance.ErrTurnNotFound, instance.ErrNotFound))
	assert.False(t, errors.Is(instance.ErrNotFound, instance.ErrTurnNotFound))
	assert.Equal(t, "interactive turn not found", instance.ErrTurnNotFound.Error())
}

var _ instance.InteractiveTurnRepository = instance.InteractiveTurnRepository(nil)
