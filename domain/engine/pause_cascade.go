package engine

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
)

// Pause cascade.
//
// Pausing a run pauses every active run it spawned, at any depth, and records
// on each descendant WHICH ancestor's pause stopped it (the cascade marker,
// SpawnLinkRepository.MarkCascadePaused). Resuming that ancestor resumes only
// the descendants carrying its marker, so a pause an operator placed on a child
// directly is never undone by resuming the parent.
//
// The walk mirrors cascadeCancel: every child from ListChildren is visited,
// terminal and already-paused ones included (they may own active descendants);
// each is re-authorized; an authorization failure halts that branch; a visited
// set bounds corrupt link cycles; and the caller detaches ctx from request
// cancellation so a disconnect cannot strand half a tree running.

// cascadePause pauses parentID's active descendants on behalf of by and returns
// how many it paused. A non-empty key selects the keyed cascade write; an empty
// key keeps the plain marker-based path.
func (e *Engine) cascadePause(ctx context.Context, parentID, by uuid.UUID, key string, visited map[uuid.UUID]bool) int {
	children, err := e.spawnLinks.ListChildren(ctx, parentID)
	if err != nil {
		slog.Error("pause cascade: failed to list children", "parentID", parentID, "error", err)
		return 0
	}
	paused := 0
	for _, child := range children {
		if visited[child.ID] {
			continue
		}
		visited[child.ID] = true

		ok, perr := e.pauseDescendant(ctx, child.ID, by, key)
		if perr != nil {
			slog.Warn("pause cascade: failed to pause child, branch not descended",
				"parentID", parentID, "childID", child.ID, "listedState", child.State, "error", perr)
			continue
		}
		if ok {
			paused++
		}
		paused += e.cascadePause(ctx, child.ID, by, key, visited)
	}
	return paused
}

// cascadeResume resumes parentID's descendants that by's pause stopped and
// returns how many it resumed. Every child is traversed: a descendant paused
// by someone else (or not paused at all) is left as it is, but a
// cascade-paused run below it is still resumed. A non-empty key selects the
// keyed read+restoring-write path.
func (e *Engine) cascadeResume(ctx context.Context, parentID, by uuid.UUID, key string, visited map[uuid.UUID]bool) int {
	children, err := e.spawnLinks.ListChildren(ctx, parentID)
	if err != nil {
		slog.Error("resume cascade: failed to list children", "parentID", parentID, "error", err)
		return 0
	}
	resumed := 0
	for _, child := range children {
		if visited[child.ID] {
			continue
		}
		visited[child.ID] = true

		ok, rerr := e.resumeDescendant(ctx, child.ID, by, key)
		if rerr != nil {
			slog.Warn("resume cascade: failed to resume child, branch not descended",
				"parentID", parentID, "childID", child.ID, "listedState", child.State, "error", rerr)
			continue
		}
		if ok {
			resumed++
		}
		resumed += e.cascadeResume(ctx, child.ID, by, key, visited)
	}
	return resumed
}

// resumeDescendant authorizes id and, if by's cascade paused it, restores it.
// A keyed cascade reads the descendant's own key, ancestor marker and saved
// state without claiming them, then rechecks the key and consumes the matching
// marker in the restoring write. A run paused from the queue goes back to the
// queue at its original position rather than starting out of turn.
func (e *Engine) resumeDescendant(ctx context.Context, id, by uuid.UUID, key string) (bool, error) {
	inst, err := e.authorizeIntervention(ctx, id)
	if err != nil {
		return false, err
	}
	if key != "" {
		if e.pauseHold == nil {
			return false, fmt.Errorf("reading held cascade pause of %s: pause hold store is not configured", id)
		}
		from, matched, err := e.pauseHold.CascadePauseFromHeld(ctx, id, by, key)
		if err != nil {
			return false, fmt.Errorf("reading held cascade pause of %s: %w", id, err)
		}
		if !matched {
			return false, nil
		}
		write := func(ctx context.Context, restore instance.PauseRestore) error {
			return e.pauseHold.RestorePausedHeld(ctx, id, key, &by, restore)
		}
		if err := e.restoreFromPauseWith(ctx, inst, from, write); err != nil {
			return false, err
		}
		e.recordIntervention(ctx, inst, instance.ActionResume, nil)
		return true, nil
	}
	from, claimed, err := e.spawnLinks.ClaimCascadePause(ctx, id, by)
	if err != nil {
		return false, fmt.Errorf("claiming cascade pause of %s: %w", id, err)
	}
	if !claimed {
		return false, nil
	}
	if err := e.restoreFromPause(ctx, inst, from); err != nil {
		return false, err
	}
	e.recordIntervention(ctx, inst, instance.ActionResume, nil)
	return true, nil
}

// pauseDescendant authorizes id and, if it is running, waiting or queued,
// moves it to paused with by's cascade marker (and key, for a keyed pause). It
// reports whether it paused the run; a run that is not pausable (terminal,
// already paused, or one that finished after it was listed) is not an error.
// An authorization or storage failure is returned so the caller stops
// descending that branch.
func (e *Engine) pauseDescendant(ctx context.Context, id, by uuid.UUID, key string) (bool, error) {
	inst, err := e.authorizeIntervention(ctx, id)
	if err != nil {
		return false, err
	}
	var (
		ok   bool
		perr error
	)
	if key != "" {
		if e.pauseHold == nil {
			return false, fmt.Errorf("cascade-pausing %s with a hold: pause hold store is not configured", id)
		}
		ok, perr = e.pauseHold.MarkCascadePausedHeld(ctx, id, by, key)
	} else {
		ok, perr = e.spawnLinks.MarkCascadePaused(ctx, id, by)
	}
	if perr != nil {
		return false, fmt.Errorf("cascade-pausing %s: %w", id, perr)
	}
	if !ok {
		return false, nil
	}
	e.eventBus.Publish(id, Event{Type: "instance.paused", Timestamp: time.Now()})
	if inst.State == instance.StateRunning {
		e.queueManager.NotifyCapacityFreed(context.Background())
	}
	e.recordIntervention(ctx, inst, instance.ActionPause, nil)
	return true, nil
}
