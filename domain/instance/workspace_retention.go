package instance

import (
	"context"
	"time"

	"github.com/arbitron/arbitron/domain/notification"
	"github.com/google/uuid"
)

// WorkspaceDir is a workspace directory found on disk, named after a run.
type WorkspaceDir struct {
	ID      uuid.UUID
	ModTime time.Time
}

// RunTreeMember is the part of a run that decides whether its tree is over.
type RunTreeMember struct {
	ID           uuid.UUID
	WorkflowName string
	State        State
	UpdatedAt    time.Time
	ExpiredAt    *time.Time
}

// RunTree lists a root run and everything it spawned, ancestors before
// descendants. Held is true when a group run started by a member is not done,
// or the tree cannot be resolved (missing parent row, link cycle, unreadable
// row). The members of a held tree may be incomplete.
type RunTree struct {
	Members []RunTreeMember
	Held    bool
}

// ExpiryNotice records when the operator was told that workspaces will be
// deleted, and the retention period that notice covered.
type ExpiryNotice struct {
	NoticedAt     time.Time
	RetentionDays int
}

// WorkspaceExpiryMarker records that the workspaces of a run tree have expired.
type WorkspaceExpiryMarker interface {
	// ExpireRunTree reads the tree of id and, if allow accepts it, marks every
	// member that has no mark, whether or not it has a directory. The read and
	// the writes are one transaction. Each write applies only to an ended run
	// unchanged since cutoff; if any member cannot be written, nothing is. It
	// reports whether the whole tree is now marked. It does not touch
	// updated_at. allow must not use the store: the transaction holds it.
	ExpireRunTree(ctx context.Context, id uuid.UUID, cutoff, at time.Time, allow func(RunTree) bool) (bool, error)
}

// WorkspaceRetentionRepository holds the records the workspace expiry sweep
// decides from.
type WorkspaceRetentionRepository interface {
	WorkspaceExpiryMarker
	// KnownWorkspaceIDs splits ids into those with a run row and those only
	// reserved by a group task. An id in neither has no run.
	KnownWorkspaceIDs(ctx context.Context, ids []uuid.UUID) (runs, reserved map[uuid.UUID]bool, err error)
	// ListRunTrees returns the tree of each id, once per tree. An id without a
	// run row has no tree.
	ListRunTrees(ctx context.Context, ids []uuid.UUID) ([]RunTree, error)
	GetExpiryNotice(ctx context.Context) (*ExpiryNotice, error) // nil when none
	// SaveExpiryNotice stores the notice and the notification in one transaction.
	SaveExpiryNotice(ctx context.Context, n ExpiryNotice, alert *notification.Notification) error
	// SetExpiryNoticeDays changes the period the stored notice covers. Without
	// a notice it does nothing.
	SetExpiryNoticeDays(ctx context.Context, days int) error
	ClearExpiryNotice(ctx context.Context) error
}
