// domain/runner/turn_stop_evidence.go
package runner

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
)

// ErrTurnRecoveryNotReady retains an intent whose previous owner may still run.
var ErrTurnRecoveryNotReady = errors.New("runner: turn recovery is not ready")

// TurnStopEvidence produces replay evidence from durable job and stop records.
type TurnStopEvidence interface {
	CanReplayTurn(ctx context.Context, in engine.TurnIntent, jobs []Job) (engine.TurnRecoveryProof, error)
}

var _ RunnerPresence = (*Hub)(nil)

// RunnerPresence reads the hub's live connection/revocation facts. *Hub implements it.
type RunnerPresence interface {
	Connected(id RunnerID) bool
	Revoked(id RunnerID) bool
}

// TurnStopEvidenceDeps: Stopper is P3 T10's supervised built-in stopper;
// Started is server start; Grace is cfg.Runners.RestartGraceSeconds.
type TurnStopEvidenceDeps struct {
	Registry Registry
	Presence RunnerPresence
	Ledger   Ledger
	Stopper  BuiltInStopper
	Grace    time.Duration
	Started  time.Time
	Clock    func() time.Time
}

type turnStopEvidence struct{ d TurnStopEvidenceDeps }

// NewTurnStopEvidence composes real liveness, revocation and stop facts.
func NewTurnStopEvidence(d TurnStopEvidenceDeps) (TurnStopEvidence, error) {
	if d.Registry == nil || d.Presence == nil || d.Ledger == nil || d.Stopper == nil || d.Started.IsZero() || d.Grace <= 0 {
		return nil, errors.New("runner: NewTurnStopEvidence requires Registry, Presence, Ledger, Stopper, Started and a positive Grace")
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	return &turnStopEvidence{d: d}, nil
}

// CanReplayTurn fences every live owner whose stop is confirmed and returns
// the fences as a replay proof. Any owner that may still run => NotReady.
func (e *turnStopEvidence) CanReplayTurn(ctx context.Context, in engine.TurnIntent, jobs []Job) (engine.TurnRecoveryProof, error) {
	proof := engine.TurnRecoveryProof{IntentID: in.ID}
	for _, j := range jobs {
		if j.RunnerID == BuiltInRunnerID {
			// StopAndWait's durable permit contract requires fencing first.
			// A previous failed stop may already have made the job terminal;
			// that does not prove its process group has exited.
			if j.State.HoldsSlot() {
				if err := e.fence(ctx, j); err != nil {
					return engine.TurnRecoveryProof{}, err
				}
			}
			if err := e.d.Stopper.StopAndWait(ctx, j.Fence()); err != nil {
				return engine.TurnRecoveryProof{}, fmt.Errorf("%w: built-in job %s not stopped: %w", ErrTurnRecoveryNotReady, j.ID, err)
			}
		} else if j.State.HoldsSlot() {
			if err := e.stopped(ctx, j); err != nil {
				return engine.TurnRecoveryProof{}, err
			}
			if err := e.fence(ctx, j); err != nil {
				return engine.TurnRecoveryProof{}, err
			}
		}
		proof.Jobs = append(proof.Jobs, engine.JobFenceRef{JobID: j.ID, RunnerID: string(j.RunnerID), Generation: j.Generation})
	}
	return proof, nil
}

func (e *turnStopEvidence) fence(ctx context.Context, j Job) error {
	if err := e.d.Ledger.Fail(ctx, j.Fence(), OutcomeRunnerLost); err != nil && !errors.Is(err, ErrFenced) {
		return fmt.Errorf("turn stop evidence: fence %s: %w", j.ID, err)
	}
	return nil
}

func (e *turnStopEvidence) stopped(ctx context.Context, j Job) error {
	if e.d.Presence.Revoked(j.RunnerID) {
		return nil // key revoked: the runner can no longer report or write
	}
	r, _, err := e.d.Registry.GetRunner(ctx, j.RunnerID)
	if errors.Is(err, ErrRunnerNotFound) {
		return nil // removed runner: confirmed loss
	}
	if err != nil {
		return fmt.Errorf("turn stop evidence: runner %s: %w", j.RunnerID, err)
	}
	if e.d.Presence.Connected(j.RunnerID) || r.Liveness != LivenessLost {
		return fmt.Errorf("%w: runner %s is %s", ErrTurnRecoveryNotReady, j.RunnerID, r.Liveness)
	}
	if e.d.Clock().Before(e.d.Started.Add(e.d.Grace)) {
		return fmt.Errorf("%w: runner %s may reconnect within the restart grace", ErrTurnRecoveryNotReady, j.RunnerID)
	}
	return nil
}
