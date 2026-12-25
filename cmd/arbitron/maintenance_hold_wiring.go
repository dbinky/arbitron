package main

import (
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/queue"
	"github.com/google/uuid"
)

// newMaintenanceHoldReporter is the one construction of the report served at
// GET /system/hold. The hold is live (a nil hold means no flag file is
// configured), the barrier is the queue's own admission barrier, and the
// samplers are the running engine's walkers and the conversation handler's
// active turns. Time stays the reporter's real clock.
func newMaintenanceHoldReporter(
	hold queue.Hold,
	barrier func(),
	walkers func() []engine.WalkerInfo,
	turns func() []uuid.UUID,
	clock engine.ActivityClock,
	cleanup *engine.CleanupActivity,
) *engine.HoldReporter {
	return engine.NewHoldReporter(hold, barrier, walkers, turns, clock, cleanup.Active, time.Now)
}
