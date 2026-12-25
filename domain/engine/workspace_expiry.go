package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
)

// ExpireWorkspaceTree marks every run in id's tree expired, with or without a
// directory, after which Retry refuses them and the caller may delete their
// directories. It reports whether the whole tree is now marked: false, with
// nothing written, when the tree has not ended, a member changed after cutoff,
// or a member has a registered walker or is in turns (the runs with an
// interactive turn, which the engine does not register).
//
// The checks and the writes are one e.walkersMu section, the lock Retry holds
// from its re-read to its running transition, so no member is retried between
// them, and one transaction, so an interruption leaves all or none marked. The
// walker check reads registrations, not contexts: a predecessor walker still
// exiting may use the workspace after its successor has replaced and removed
// the id's current entry. Deleting the directories is the caller's job, because
// it can be slow and must not happen under the lock.
//
// Like AdoptStrandedParent, this is sound only while one serving runtime owns
// the database: walker ownership is process-local.
func (e *Engine) ExpireWorkspaceTree(ctx context.Context, id uuid.UUID, cutoff, at time.Time, turns map[uuid.UUID]bool) (bool, error) {
	e.walkersMu.Lock()
	defer e.walkersMu.Unlock()
	if e.workspaceExpiry == nil {
		return false, errors.New("expiring workspaces: engine has no WorkspaceExpiryMarker (SetWorkspaceExpiry)")
	}
	live := maps.Clone(turns)
	if live == nil {
		live = map[uuid.UUID]bool{}
	}
	for reg := range e.registrations {
		live[reg.instanceID] = true
	}
	marked, err := e.workspaceExpiry.ExpireRunTree(ctx, id, cutoff, at, func(tree instance.RunTree) bool {
		return treeEnded(tree, live) && treeUnchangedSince(tree, cutoff)
	})
	if err != nil {
		return false, fmt.Errorf("expiring workspaces: %w", err)
	}
	return marked, nil
}

// SetWorkspaceExpiry wires the marker ExpireWorkspaceTree writes through. A nil
// marker is rejected so a missed wiring step cannot pass unnoticed. Configure
// before serving.
func (e *Engine) SetWorkspaceExpiry(m instance.WorkspaceExpiryMarker) {
	if m == nil {
		panic("engine: SetWorkspaceExpiry requires a non-nil WorkspaceExpiryMarker")
	}
	e.walkersMu.Lock()
	defer e.walkersMu.Unlock()
	e.workspaceExpiry = m
}
