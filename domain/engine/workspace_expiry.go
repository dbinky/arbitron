package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
)

// ExpireWorkspace marks id's workspace expired, after which Retry refuses the
// run and the caller may delete the directory. It reports whether it wrote the
// mark: false when a walker is still registered for id, or when the run is not
// ended, is already marked, or changed after cutoff.
//
// The walker check and the conditional write are one e.walkersMu section, the
// lock Retry holds from its re-read to its running transition, so a run is
// never both retried and marked. The check reads registrations, not contexts: a
// predecessor walker still exiting may use the workspace after its successor
// has replaced and removed the id's current entry. Deleting the directory is
// the caller's job, because it can be slow and must not happen under the lock.
//
// Like AdoptStrandedParent, this is sound only while one serving runtime owns
// the database: walker ownership is process-local.
func (e *Engine) ExpireWorkspace(ctx context.Context, id uuid.UUID, cutoff, at time.Time) (bool, error) {
	e.walkersMu.Lock()
	defer e.walkersMu.Unlock()
	if e.workspaceExpiry == nil {
		return false, errors.New("expiring workspace: engine has no WorkspaceExpiryMarker (SetWorkspaceExpiry)")
	}
	for reg := range e.registrations {
		if reg.instanceID == id {
			return false, nil
		}
	}
	marked, err := e.workspaceExpiry.MarkWorkspaceExpired(ctx, id, cutoff, at)
	if err != nil {
		return false, fmt.Errorf("expiring workspace: %w", err)
	}
	return marked, nil
}

// SetWorkspaceExpiry wires the marker ExpireWorkspace writes through. A nil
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
