package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/arbitron/arbitron/domain/instance"
)

// InstanceListWindowLimit is the single row cap shared by the instance list
// and dismiss-all category window.
const InstanceListWindowLimit = 500

// EnrichedInstanceLister is the authorized list port; *Engine satisfies it and
// applies the identity-derived visibility constraint.
type EnrichedInstanceLister interface {
	ListEnriched(ctx context.Context, filters instance.ListFilters) ([]instance.EnrichedInstanceSummary, error)
}

// ActingUserFunc resolves the user whose dismissals apply to this list.
type ActingUserFunc func(ctx context.Context) (uuid.UUID, error)

// InstanceListRequest carries only caller-supplied narrowing; the visibility
// fields of instance.ListFilters are service-set and never derived from it.
type InstanceListRequest struct {
	State                     *instance.State
	Since                     *time.Time
	WorkflowName              *string
	ParentScope               instance.ParentScope
	ParentInstanceID          *uuid.UUID
	ActiveDescendantAncestors bool
	IncludeDismissed          bool
	// Limit <= 0 means the shared window; larger values clamp to it.
	Limit, Offset int
}

// InstanceListEntry is one visible row and whether the acting user dismissed it.
type InstanceListEntry struct {
	Summary   instance.EnrichedInstanceSummary
	Dismissed bool
}

// InstanceListPage is the result of one list call.
type InstanceListPage struct {
	Items []InstanceListEntry
}

var (
	// ErrInstanceListActingUser wraps a failure to resolve the dismissal user.
	ErrInstanceListActingUser = errors.New("instance list: resolve acting user")
	// ErrInstanceListDismissals wraps a failure to load the dismissed set.
	ErrInstanceListDismissals = errors.New("instance list: load dismissals")
)

// InstanceListQuery is the dismissal-aware instance list shared by REST and
// (phase 5) MCP.
type InstanceListQuery struct {
	lister     EnrichedInstanceLister
	dismissals instance.DismissalRepository
	actingUser ActingUserFunc
}

// NewInstanceListQuery resolves the acting user with users.GetDefaultUser —
// the rule REST's DefaultUserResolver applies today. A nil dismissals or users
// disables dismissal filtering (the REST Null Object behaviour).
func NewInstanceListQuery(lister EnrichedInstanceLister, dismissals instance.DismissalRepository, users instance.UserRepository) *InstanceListQuery {
	if dismissals == nil || users == nil {
		return &InstanceListQuery{lister: lister}
	}
	return &InstanceListQuery{lister: lister, dismissals: dismissals, actingUser: users.GetDefaultUser}
}

// NewInstanceListQueryFor uses an explicit acting-user resolver.
func NewInstanceListQueryFor(lister EnrichedInstanceLister, dismissals instance.DismissalRepository, actingUser ActingUserFunc) *InstanceListQuery {
	if dismissals == nil || actingUser == nil {
		return &InstanceListQuery{lister: lister}
	}
	return &InstanceListQuery{lister: lister, dismissals: dismissals, actingUser: actingUser}
}

// List returns the authorized window with the acting user's dismissals
// applied. instance.ErrNotFound from the lister is returned unchanged.
func (q *InstanceListQuery) List(ctx context.Context, req InstanceListRequest) (InstanceListPage, error) {
	limit := req.Limit
	if limit <= 0 || limit > InstanceListWindowLimit {
		limit = InstanceListWindowLimit
	}
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}
	filters := instance.ListFilters{
		State:                     req.State,
		Since:                     req.Since,
		WorkflowName:              req.WorkflowName,
		Limit:                     limit,
		Offset:                    offset,
		ParentScope:               req.ParentScope,
		ParentInstanceID:          req.ParentInstanceID,
		ActiveDescendantAncestors: req.ActiveDescendantAncestors,
	}
	rows, err := q.lister.ListEnriched(ctx, filters)
	if err != nil {
		return InstanceListPage{}, err
	}

	dismissed := map[uuid.UUID]bool{}
	if q.dismissals != nil {
		user, err := q.actingUser(ctx)
		if err != nil {
			return InstanceListPage{}, fmt.Errorf("%w: %w", ErrInstanceListActingUser, err)
		}
		dismissed, err = q.dismissals.DismissedIDs(ctx, user)
		if err != nil {
			return InstanceListPage{}, fmt.Errorf("%w: %w", ErrInstanceListDismissals, err)
		}
	}

	items := make([]InstanceListEntry, 0, len(rows))
	for _, r := range rows {
		isDismissed := dismissed[r.ID]
		if isDismissed && !req.IncludeDismissed {
			continue
		}
		items = append(items, InstanceListEntry{Summary: r, Dismissed: isDismissed})
	}
	return InstanceListPage{Items: items}, nil
}
