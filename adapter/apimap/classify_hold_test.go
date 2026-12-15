package apimap

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// A held server refuses work started by hand: a temporary 503, never a
// permanent conflict, and it wins over any other sentinel wrapped with it.
func TestClassify_MaintenanceHoldIsTemporary(t *testing.T) {
	held := fmt.Errorf("instance x: %w", engine.ErrMaintenanceHold)
	want := Classification{Status: http.StatusServiceUnavailable, Code: "MAINTENANCE_HOLD"}
	assert.Equal(t, want, Classify(held))
	assert.Equal(t, want, Classify(errors.Join(held, instance.ErrNotRunning)), "the hold wins over a wrapped conflict")
}
