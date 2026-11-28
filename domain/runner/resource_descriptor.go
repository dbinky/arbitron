package runner

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/google/uuid"
)

const (
	ResourceKindWorkspace  = "workspace"
	ResourceKindResolution = "resolution"
)

// ErrMissingResourceDescriptor prevents launching an incompletely described resource job.
var ErrMissingResourceDescriptor = errors.New("runner: job has no valid resource descriptor")

// ResourceDescriptor names the separately owned resource a job mutates. It never
// includes the trusted source staging directory or replaces the parent RunID.
// The workspace attempt supplies Fence and CheckpointRef before execution.
type ResourceDescriptor struct {
	ID            uuid.UUID
	Kind          string
	WorkDir       string
	Fence         engine.ResourceFenceRef
	CheckpointRef string
}

// ResolutionDescriptor describes the private execution copy of a resolution.
func ResolutionDescriptor(r engine.ResolutionResource) *ResourceDescriptor {
	return &ResourceDescriptor{ID: r.ID, Kind: ResourceKindResolution, WorkDir: r.WorkDir}
}

// Validate rejects missing or incomplete resource evidence.
func (d *ResourceDescriptor) Validate() error {
	if d == nil {
		return ErrMissingResourceDescriptor
	}
	if d.ID == uuid.Nil || (d.Kind != ResourceKindWorkspace && d.Kind != ResourceKindResolution) || !filepath.IsAbs(d.WorkDir) {
		return fmt.Errorf("%w: id/kind/workdir", ErrMissingResourceDescriptor)
	}
	if d.Fence != (engine.ResourceFenceRef{}) {
		if err := d.Fence.Validate(); err != nil {
			return fmt.Errorf("%w: %v", ErrMissingResourceDescriptor, err)
		}
	}
	return nil
}

// WorkspaceResourceID selects storage identity without changing authorization identity.
func WorkspaceResourceID(er ExecRequirements, job StepJob) uuid.UUID {
	if job.Resource != nil {
		return job.Resource.ID
	}
	return er.RunID
}

// ResolutionPins reads the pin by exact session invocation and resolution identity.
type ResolutionPins interface {
	PinForResolution(ctx context.Context, invocationID uuid.UUID, id engine.GroupResolutionIdentity) (RunnerID, bool, error)
}
