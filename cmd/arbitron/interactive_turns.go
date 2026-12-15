package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
)

// interactiveTurnRetention: finished accepted turns are kept this long.
const interactiveTurnRetention = 7 * 24 * time.Hour

// interactiveTurnShutdownTimeout bounds joining detached turns on close.
var interactiveTurnShutdownTimeout = 10 * time.Second

// startInteractiveTurns runs first in Start: a turn still pending was
// interrupted by the previous process (crash or kill), so it is failed with
// TURN_INTERRUPTED; week-old finished turns are pruned; then the lifecycle
// context is installed so accepted turns run until shutdown.
func (ds *domainStack) startInteractiveTurns(ctx context.Context) error {
	if ds.turnRepo == nil || ds.interactiveTurns == nil {
		return errors.New("interactive turns: store or service is not wired")
	}
	now := time.Now().UTC().Truncate(time.Second)
	code, message := engine.ClassifyTurnFailure(context.Canceled)
	interrupted, err := ds.turnRepo.FailPending(ctx, code, message, now)
	if err != nil {
		return fmt.Errorf("interactive turns: interrupt pending turns: %w", err)
	}
	pruned, err := ds.turnRepo.DeleteFinishedBefore(ctx, now.Add(-interactiveTurnRetention))
	if err != nil {
		return fmt.Errorf("interactive turns: prune finished turns: %w", err)
	}
	if interrupted > 0 || pruned > 0 {
		logger := ds.logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.Info("interactive turns recovered", "interrupted", interrupted, "pruned", pruned)
	}
	ds.interactiveTurns.SetLifetimeContext(ctx)
	return nil
}

// waitInteractiveTurns joins detached turns (bounded) so their outcome is
// stored before the database closes. The lifecycle context is already
// cancelled when close calls it.
func (ds *domainStack) waitInteractiveTurns(logger *slog.Logger) {
	waiter, ok := ds.interactiveTurns.(interface{ WaitDetachedTurns(time.Duration) bool })
	if !ok {
		return
	}
	if !waiter.WaitDetachedTurns(interactiveTurnShutdownTimeout) {
		logger.Warn("interactive turns still running at shutdown", "timeout", interactiveTurnShutdownTimeout)
	}
}
