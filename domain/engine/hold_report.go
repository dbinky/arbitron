package engine

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/queue"
	"github.com/google/uuid"
)

// HoldReport is one point-in-time observation of the serving runtime: whether
// the maintenance hold is raised, which walkers and interactive turns are live,
// and when an instance last changed. Promotion's drain and the ARB-epic
// stalled-launch procedure (decision 0022) read it; see the HoldReporter
// contract for how each value is sampled.
type HoldReport struct {
	Held       bool
	Configured bool
	Walkers    []WalkerInfo
	Turns      []uuid.UUID
	// LastInstanceUpdate is the newest write to any instance row, and the zero
	// time when there is no instance at all.
	LastInstanceUpdate time.Time
	// QuietSeconds is how long the server has been quiet for: whole seconds
	// since the quiet interval started, never negative.
	QuietSeconds int64
	// Quiet needs a quiet interval of at least quietThreshold seconds, no
	// walker, no turn (decision 0030) and no workspace cleanup in flight.
	Quiet bool
}

const (
	// quietThreshold is decision 0030's quiet window: ten whole seconds with no
	// walker, no turn and no newer instance write.
	quietThreshold = 10
	// storedTimestampPrecision is how coarsely the database keeps updated_at
	// (whole seconds), so a write stamped at T may be read as up to a second
	// older. The quiet interval therefore starts at the stored update plus one
	// second, never at the update itself.
	storedTimestampPrecision = time.Second
)

// HoldReporter builds the maintenance report from the live hold, the queue's
// admission barrier, the engine's walker registry, the conversation handler's
// active turns and the activity clock. Authorization lives here, in the
// service: a report is admin-only, and a refused report reads no collaborator.
//
// Sampling order is hold, barrier (only while held), a captured now, walkers,
// turns, workspace cleanup, then the clock. Reading the hold first matters for
// cleanup too: see CleanupActivity. Quiet is measured against the captured now, so a
// report that stalls between its samples can only under-state how long the
// server has been quiet — it can never claim quiet over activity it did not
// see.
//
// The empty-table quiet start is the one piece of state the reporter keeps. With
// no instance at all there is no stored write to age, so the interval starts at
// the first report that saw the table empty; the next non-empty read resets it.
type HoldReporter struct {
	hold    queue.Hold
	barrier func()
	walkers func() []WalkerInfo
	turns   func() []uuid.UUID
	clock   ActivityClock
	cleanup func() bool

	// now is the time source, so a test can script a stalled or future read.
	now func() time.Time

	mu sync.Mutex
	// emptySince is the quiet start recorded by the first report that saw the
	// instances table empty, and seenEmpty says whether it is still in force.
	emptySince time.Time
	seenEmpty  bool
}

// NewHoldReporter constructs a reporter. A nil hold means the flag file is not
// configured: the report then never reads a hold and answers
// Held=false, Configured=false. Every other collaborator is required.
func NewHoldReporter(
	hold queue.Hold,
	barrier func(),
	walkers func() []WalkerInfo,
	turns func() []uuid.UUID,
	clock ActivityClock,
	cleanup func() bool,
	now func() time.Time,
) *HoldReporter {
	return &HoldReporter{
		hold:    hold,
		barrier: barrier,
		walkers: walkers,
		turns:   turns,
		clock:   clock,
		cleanup: cleanup,
		now:     now,
	}
}

// Report observes the serving runtime. Authorization comes first: with no
// identity it returns identity.ErrUnauthenticated, and for a non-admin
// identity.ErrForbidden, without reading the hold, barrier, clock or samplers.
// A clock error is returned with no report at all.
func (r *HoldReporter) Report(ctx context.Context) (HoldReport, error) {
	if err := authorizeHoldReport(ctx); err != nil {
		return HoldReport{}, err
	}

	// Non-nil lists: the wire shape says walkers and turns are [] never null.
	report := HoldReport{Walkers: []WalkerInfo{}, Turns: []uuid.UUID{}}

	if r.hold != nil {
		report.Configured = true
		report.Held = r.hold.Held(ctx)
	}
	if report.Held {
		// Any admission that passed its final clear read has registered its
		// walker once the barrier returns, so the samples below cover it.
		r.barrier()
	}

	// Capture now BEFORE sampling: a stall after this point can only make the
	// quiet interval look shorter than it was.
	now := r.now()

	report.Walkers = append(report.Walkers, r.walkers()...)
	report.Turns = append(report.Turns, r.turns()...)
	// Workspace cleanup changes files without a walker, a turn or an instance
	// write, so nothing above or below sees it.
	cleaning := r.cleanup()

	last, err := r.clock.LatestInstanceUpdate(ctx)
	if err != nil {
		return HoldReport{}, fmt.Errorf("hold report: reading the activity clock: %w", err)
	}
	report.LastInstanceUpdate = last

	start := r.quietStart(now, last)
	if !start.After(now) {
		report.QuietSeconds = int64(now.Sub(start) / time.Second)
	}
	report.Quiet = !cleaning &&
		len(report.Walkers) == 0 &&
		len(report.Turns) == 0 &&
		report.QuietSeconds >= quietThreshold
	return report, nil
}

// quietStart returns the instant the current quiet interval started. A stored
// update ages from one second after the write (the column keeps whole seconds),
// and an empty table ages from the first report that saw it empty.
func (r *HoldReporter) quietStart(now, last time.Time) time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !last.IsZero() {
		r.seenEmpty = false
		r.emptySince = time.Time{}
		return last.Add(storedTimestampPrecision)
	}
	if !r.seenEmpty {
		r.seenEmpty = true
		r.emptySince = now
	}
	return r.emptySince
}

// authorizeHoldReport applies the service-layer authorization boundary
// (AGENTS.md): the maintenance report is admin-only, and it is refused here so
// no caller can read it by bypassing the route gate.
func authorizeHoldReport(ctx context.Context) error {
	id, ok := identity.FromContext(ctx)
	if !ok {
		return identity.ErrUnauthenticated
	}
	if !id.IsAdmin() {
		return identity.ErrForbidden
	}
	return nil
}
