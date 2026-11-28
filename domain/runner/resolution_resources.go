package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
)

var (
	// ErrResolutionClosed prevents materialization into a closed attempt.
	ErrResolutionClosed = errors.New("runner: resolution resource is closed")
	// ErrResolutionResourceConflict rejects changes to a registered resource.
	ErrResolutionResourceConflict = errors.New("runner: resolution resource conflicts with its registration")
)

// ResolutionGit exports standalone Git state and imports committed staging.
type ResolutionGit interface {
	ExportResolution(context.Context, string, string) error
	ImportResolution(context.Context, string, string) error
}

// ResolutionResourceDeps are the shared resource coordinator collaborators.
type ResolutionResourceDeps struct {
	Git         ResolutionGit
	Registry    ResolutionResourceRegistry
	Checkpoints CheckpointStore
	Resources   ResourceLeaseStore
	Root        string
}

type resolutionResources struct{ d ResolutionResourceDeps }

var _ engine.ResolutionResourcePort = (*resolutionResources)(nil)

// NewResolutionResources builds the resolution resource coordinator.
func NewResolutionResources(d ResolutionResourceDeps) (engine.ResolutionResourcePort, error) {
	if d.Git == nil || d.Registry == nil || d.Checkpoints == nil || d.Resources == nil || !filepath.IsAbs(d.Root) {
		return nil, errors.New("runner: resolution resources require git, registry, checkpoints, resource leases and an absolute root")
	}
	return &resolutionResources{d: d}, nil
}

// PrepareResolution exports trusted staging to a private copy and bootstraps
// its immutable baseline. Existing committed progress is never overwritten.
func (r *resolutionResources) PrepareResolution(ctx context.Context, id engine.GroupResolutionIdentity, stagingDir string) (engine.ResolutionResource, error) {
	id.Open = true
	rid := engine.ResolutionResourceID(id)
	res := engine.ResolutionResource{ID: rid, Identity: id, SourceDir: filepath.Clean(stagingDir), WorkDir: filepath.Join(r.d.Root, ".runner-resources", "resolutions", rid.String())}
	if err := res.Validate(); err != nil {
		return engine.ResolutionResource{}, err
	}
	if existing, err := r.d.Registry.GetResolution(ctx, rid); err == nil {
		if !existing.Identity.Open {
			return engine.ResolutionResource{}, fmt.Errorf("prepare resolution %s: %w", rid, ErrResolutionClosed)
		}
		if existing != res {
			return engine.ResolutionResource{}, fmt.Errorf("%w: %s", ErrResolutionResourceConflict, rid)
		}
		if _, ok, err := r.d.Checkpoints.Latest(ctx, rid); err != nil {
			return engine.ResolutionResource{}, err
		} else if ok {
			return existing, nil
		}
	} else if !errors.Is(err, instance.ErrNotFound) {
		return engine.ResolutionResource{}, err
	}
	if err := r.d.Git.ExportResolution(ctx, res.SourceDir, res.WorkDir); err != nil {
		return engine.ResolutionResource{}, fmt.Errorf("prepare resolution %s: %w", rid, err)
	}
	if err := r.d.Registry.EnsureResolution(ctx, res); err != nil {
		return engine.ResolutionResource{}, err
	}
	if _, _, err := r.d.Checkpoints.Commit(ctx, rid, res.WorkDir); err != nil {
		return engine.ResolutionResource{}, fmt.Errorf("prepare resolution %s: baseline: %w", rid, err)
	}
	return res, nil
}

// MaterializeResolution imports only the exact committed snapshot under the
// resource claim and records success after the staging write completes.
func (r *resolutionResources) MaterializeResolution(ctx context.Context, res engine.ResolutionResource, committed engine.WorkspaceCompletion) error {
	if err := r.checkOpen(ctx, res); err != nil {
		return err
	}
	if committed.Resource.Key != engine.ResolutionResourceKey(res.ID) {
		return fmt.Errorf("materialize %s: receipt names resource %q", res.ID, committed.Resource.Key)
	}
	ref, err := ParseCheckpointRef(committed.Ref)
	if err != nil || ref.RunID != res.ID {
		return fmt.Errorf("materialize %s: ref %q does not name this resource", res.ID, committed.Ref)
	}
	latest, ok, err := r.d.Checkpoints.Latest(ctx, res.ID)
	if err != nil {
		return err
	}
	if !ok || latest != ref {
		return fmt.Errorf("materialize %s: %w (%s)", res.ID, engine.ErrResolutionNotCommitted, committed.Ref)
	}
	if done, err := r.d.Registry.MaterializedRef(ctx, res.ID); err != nil {
		return err
	} else if done == committed.Ref {
		return nil
	}
	fence, err := r.d.Resources.Claim(ctx, engine.ResolutionResourceKey(res.ID), "materialize", BuiltInRunnerID)
	if err != nil {
		return fmt.Errorf("materialize %s: claim resource: %w", res.ID, err)
	}
	defer func() { _ = r.d.Resources.Release(context.WithoutCancel(ctx), fence) }()
	// Close takes the same claim; re-read before any filesystem mutation.
	if err := r.checkOpen(ctx, res); err != nil {
		return err
	}
	tmp := filepath.Join(r.d.Root, ".runner-resources", "materialize", res.ID.String()+"-"+uuid.NewString())
	defer os.RemoveAll(tmp)
	if err := r.d.Checkpoints.Restore(ctx, ref, tmp); err != nil {
		return fmt.Errorf("materialize %s: restore: %w", res.ID, err)
	}
	if err := r.d.Git.ImportResolution(ctx, tmp, res.SourceDir); err != nil {
		return fmt.Errorf("materialize %s: import: %w", res.ID, err)
	}
	return r.d.Registry.MarkMaterialized(ctx, res.ID, committed)
}

// RestoreBuiltIn restores only into the resource's registered private directory.
func (r *resolutionResources) RestoreBuiltIn(ctx context.Context, resourceID uuid.UUID, dir string) error {
	stored, err := r.d.Registry.GetResolution(ctx, resourceID)
	if err != nil {
		return err
	}
	if filepath.Clean(dir) != stored.WorkDir {
		return fmt.Errorf("restore resolution %s: %q is not its private work dir", resourceID, dir)
	}
	ref, ok, err := r.d.Checkpoints.Latest(ctx, resourceID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("restore resolution %s: %w", resourceID, engine.ErrResolutionNotCommitted)
	}
	return r.d.Checkpoints.Restore(ctx, ref, stored.WorkDir)
}

func (r *resolutionResources) GetResolution(ctx context.Context, id uuid.UUID) (engine.ResolutionResource, error) {
	return r.d.Registry.GetResolution(ctx, id)
}

// CloseResolution serializes closure with materialization on the durable claim.
// A busy claim leaves the attempt open.
func (r *resolutionResources) CloseResolution(ctx context.Context, id uuid.UUID) error {
	fence, err := r.d.Resources.Claim(ctx, engine.ResolutionResourceKey(id), "close", BuiltInRunnerID)
	if err != nil {
		return fmt.Errorf("close resolution %s: claim resource: %w", id, err)
	}
	defer func() { _ = r.d.Resources.Release(context.WithoutCancel(ctx), fence) }()
	return r.d.Registry.CloseResolution(ctx, id)
}

func (r *resolutionResources) checkOpen(ctx context.Context, res engine.ResolutionResource) error {
	stored, err := r.d.Registry.GetResolution(ctx, res.ID)
	if err != nil {
		return err
	}
	if !stored.Identity.Open {
		return fmt.Errorf("resolution %s: %w", res.ID, ErrResolutionClosed)
	}
	if stored != res {
		return fmt.Errorf("%w: %s", ErrResolutionResourceConflict, res.ID)
	}
	return nil
}

// ResolutionResourceRegistry persists resolution resources and materialization state.
type ResolutionResourceRegistry interface {
	EnsureResolution(ctx context.Context, r engine.ResolutionResource) error
	GetResolution(ctx context.Context, id uuid.UUID) (engine.ResolutionResource, error)
	MarkMaterialized(ctx context.Context, id uuid.UUID, c engine.WorkspaceCompletion) error
	MaterializedRef(ctx context.Context, id uuid.UUID) (string, error)
	CloseResolution(ctx context.Context, id uuid.UUID) error
}
