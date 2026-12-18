package apimap

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/arbitron/arbitron/domain/instance"
)

// ErrParentLookup marks an inconclusive parent visibility lookup: the read
// cannot tell whether the run has a parent, so the detail read must fail rather
// than present the run as a root.
var ErrParentLookup = errors.New("failed to resolve parent instance")

// InstanceGetter is the service-layer read through which the parent visibility
// check is authorized. Both the REST service and the MCP engine satisfy it.
type InstanceGetter interface {
	GetInstance(ctx context.Context, id uuid.UUID) (*instance.Instance, error)
}

// VisibleParentID returns the parent's id when inst has a parent the caller may
// view. A root run, a missing parent and a parent hidden from the caller all
// return nil, nil: none of them discloses ancestry. Any other lookup failure,
// including a lookup that returns neither a parent nor an error, is
// ErrParentLookup so the caller fails the read instead of guessing.
func VisibleParentID(ctx context.Context, svc InstanceGetter, inst *instance.Instance) (*string, error) {
	if inst.ParentInstanceID == nil {
		return nil, nil
	}
	parent, err := svc.GetInstance(ctx, *inst.ParentInstanceID)
	if err != nil {
		if errors.Is(err, instance.ErrNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %w", ErrParentLookup, err)
	}
	if parent == nil {
		return nil, ErrParentLookup
	}
	id := parent.ID.String()
	return &id, nil
}
