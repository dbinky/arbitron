package engine

import (
	"errors"

	"github.com/arbitron/arbitron/domain/queue"
)

// ErrMaintenanceHold reports that work started by hand was refused because the
// server is held. Callers match it with errors.Is.
var ErrMaintenanceHold = errors.New("engine: server is held for maintenance")

// SetMaintenanceHold sets the hold gate consulted by Retry and interactive
// sends. Nil (unset) means no hold, preserving today's behaviour.
func (e *Engine) SetMaintenanceHold(h queue.Hold) {
	e.walkersMu.Lock()
	defer e.walkersMu.Unlock()
	e.maintenanceHold = h
}
