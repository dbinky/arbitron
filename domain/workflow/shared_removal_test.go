package workflow_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/arbitron/arbitron/adapter/filesystem"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Only the failing boundary is decorated; manifests, visibility, identity and
// audit events still live in the real filesystem and SQLite stores.
type removalRepo struct {
	*filesystem.WorkflowRepo
	beforeDelete func(context.Context) error
	afterDelete  func()
}

func (r *removalRepo) Delete(ctx context.Context, scope workflow.Scope, name string) error {
	if r.beforeDelete != nil {
		if err := r.beforeDelete(ctx); err != nil {
			return err
		}
	}
	if err := r.WorkflowRepo.Delete(ctx, scope, name); err != nil {
		return err
	}
	if r.afterDelete != nil {
		r.afterDelete()
	}
	return nil
}

type removalPublications struct {
	*adaptsqlite.PublishedWorkflowRepo
	deleteErr error
}

func (p *removalPublications) Delete(ctx context.Context, name string) error {
	if p.deleteErr != nil {
		return p.deleteErr
	}
	return p.PublishedWorkflowRepo.Delete(ctx, name)
}

type removalRegistry struct {
	workflow.Registry
	deleteErr error
}

func (r *removalRegistry) Delete(ctx context.Context, id uuid.UUID) error {
	if r.deleteErr != nil {
		return r.deleteErr
	}
	return r.Registry.Delete(ctx, id)
}

type removalFixture struct {
	*commitFixture
	svc      *workflow.Service
	repo     *removalRepo
	pubs     *removalPublications
	registry *removalRegistry
	ctx      context.Context
}

func newRemovalFixture(t *testing.T) *removalFixture {
	t.Helper()
	f := newCommitFixture(t, true)
	r := &removalFixture{commitFixture: f, repo: &removalRepo{WorkflowRepo: f.repo},
		pubs: &removalPublications{PublishedWorkflowRepo: f.pubs}, registry: &removalRegistry{Registry: f.registry},
		ctx: ctxWith(uuid.MustParse("00000000-0000-0000-0000-000000000001"), true)}
	st, err := workflow.NewRevisionStamper(r.repo, workflow.StamperDeps{Journal: f.journal, Requester: f.requester, Settler: f.source})
	require.NoError(t, err)
	r.svc = workflow.NewWorkflowService(r.repo, r.pubs)
	r.svc.SetRegistry(r.registry)
	r.svc.SetRevisionStamper(st)
	r.svc.SetMutationCoordinator(f.repo)
	r.svc.SetActiveInstanceCounter(newFakeActiveCounter())
	r.svc.SetAudit(audit.NewService(adaptsqlite.NewAuditRepo(f.db)))
	require.NoError(t, r.svc.Create(r.ctx, "source", stampWorkflow()))
	require.NoError(t, r.svc.Publish(r.ctx, "source", "restricted", workflow.VisibilityDepartment, "secret"))
	return r
}

func (f *removalFixture) assertRemovedOnce(t *testing.T, op func(context.Context, string) error, action string) {
	t.Helper()
	require.NoError(t, op(f.ctx, "restricted"), "retry completes cleanup")
	require.ErrorIs(t, op(f.ctx, "restricted"), workflow.ErrNotFound, "a completed request cannot land again")
	require.NoDirExists(t, filepath.Join(f.base, "shared", "restricted"))
	_, published, err := f.pubs.PublicationOf(f.ctx, "restricted")
	require.NoError(t, err)
	require.False(t, published)
	_, err = f.registry.Resolve(f.ctx, "restricted")
	require.ErrorIs(t, err, workflow.ErrNotFound)
	_, err = f.svc.Load(f.ctx, "source")
	require.NoError(t, err, "the private source survives")
	events, err := adaptsqlite.NewAuditRepo(f.db).ListByTarget(f.ctx, "restricted")
	require.NoError(t, err)
	count := 0
	for _, event := range events {
		if event.Action == action {
			count++
		}
	}
	require.Equal(t, 1, count, "one successful removal audit, none for the failed attempt or retry")
}

func TestServiceSharedRemoval_FolderFailurePreservesVisibility(t *testing.T) {
	for _, unpublish := range []bool{false, true} {
		for _, cancelAtDelete := range []bool{false, true} {
			name := "delete"
			if unpublish {
				name = "unpublish"
			}
			if cancelAtDelete {
				name += "/cancelled"
			}
			t.Run(name, func(t *testing.T) {
				f := newRemovalFixture(t)
				op, action := f.svc.Delete, audit.ActionWorkflowDelete
				if unpublish {
					op, action = f.svc.Unpublish, audit.ActionWorkflowUnpublish
				}
				path := filepath.Join(f.base, "shared", "restricted", "workflow.json")
				before, err := os.ReadFile(path)
				require.NoError(t, err)
				publication, _, err := f.pubs.PublicationOf(f.ctx, "restricted")
				require.NoError(t, err)
				ctx, cancel := context.WithCancel(f.ctx)
				defer cancel()
				fault := errors.New("disk unavailable")
				if cancelAtDelete {
					fault = context.Canceled
				}
				f.repo.beforeDelete = func(context.Context) error {
					if cancelAtDelete {
						cancel()
					}
					return fault
				}
				require.ErrorIs(t, op(ctx, "restricted"), fault)
				after, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, before, after)
				got, published, err := f.pubs.PublicationOf(f.ctx, "restricted")
				require.NoError(t, err)
				require.True(t, published, "a failed removal must retain its visibility gate")
				require.Equal(t, publication, got)
				_, err = f.svc.Load(ctxWith(uuid.New(), false), "restricted")
				require.ErrorIs(t, err, workflow.ErrNotFound, "department content must remain hidden")
				f.repo.beforeDelete = nil
				f.assertRemovedOnce(t, op, action)
			})
		}
	}
}

func TestServiceSharedRemoval_MetadataFailureCanRetry(t *testing.T) {
	for _, unpublish := range []bool{false, true} {
		for _, boundary := range []string{"publication", "cancel-after-files", "registry"} {
			// A missing publication already makes an unpublish return not-found;
			// Delete is the cleanup operation for that final registry remnant.
			if unpublish && boundary == "registry" {
				continue
			}
			name := "delete/"
			if unpublish {
				name = "unpublish/"
			}
			t.Run(name+boundary, func(t *testing.T) {
				f := newRemovalFixture(t)
				op, action := f.svc.Delete, audit.ActionWorkflowDelete
				if unpublish {
					op, action = f.svc.Unpublish, audit.ActionWorkflowUnpublish
				}
				fault := errors.New("metadata unavailable")
				ctx, cancel := context.WithCancel(f.ctx)
				defer cancel()
				switch boundary {
				case "publication":
					f.pubs.deleteErr = fault
				case "registry":
					f.registry.deleteErr = fault
				case "cancel-after-files":
					f.repo.afterDelete = cancel
					fault = context.Canceled
				}
				require.ErrorIs(t, op(ctx, "restricted"), fault)
				require.NoDirExists(t, filepath.Join(f.base, "shared", "restricted"), "files go before visibility metadata")
				_, published, err := f.pubs.PublicationOf(f.ctx, "restricted")
				require.NoError(t, err)
				require.Equal(t, boundary != "registry", published)
				_, err = f.registry.Resolve(f.ctx, "restricted")
				require.NoError(t, err, "identity permits cleanup retry")
				f.repo.afterDelete, f.pubs.deleteErr, f.registry.deleteErr = nil, nil, nil
				f.assertRemovedOnce(t, op, action)
			})
		}
	}
}

// Final-step registry failure has a different recovery contract: the missing
// publication makes Unpublish return not-found, while Delete can finish cleanup.
func TestServiceSharedRemoval_UnpublishRegistryFailureRecoversWithDelete(t *testing.T) {
	f := newRemovalFixture(t)
	entry, err := f.registry.Resolve(f.ctx, "restricted")
	require.NoError(t, err)
	fault := errors.New("registry unavailable")
	f.registry.deleteErr = fault
	require.ErrorIs(t, f.svc.Unpublish(f.ctx, "restricted"), fault)
	require.NoDirExists(t, filepath.Join(f.base, "shared", "restricted"))
	_, published, err := f.pubs.PublicationOf(f.ctx, "restricted")
	require.NoError(t, err)
	require.False(t, published)
	f.registry.deleteErr = nil
	require.ErrorIs(t, f.svc.Unpublish(f.ctx, "restricted"), workflow.ErrNotFound)
	require.ErrorIs(t, f.svc.Publish(f.ctx, "source", "restricted", workflow.VisibilityDepartment, "secret"), workflow.ErrAlreadyExists,
		"the registry still reserves the name until cleanup")
	f.assertRemovedOnce(t, f.svc.Delete, audit.ActionWorkflowDelete)
	var unpublishes int
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM audit_events WHERE target = ? AND action = ?`, "restricted", audit.ActionWorkflowUnpublish).Scan(&unpublishes))
	require.Zero(t, unpublishes, "recovery records a successful delete, not a successful unpublish")
	require.NoError(t, f.svc.Publish(f.ctx, "source", "restricted", workflow.VisibilityDepartment, "secret"))
	republished, err := f.registry.Resolve(f.ctx, "restricted")
	require.NoError(t, err)
	require.NotEqual(t, entry.ID, republished.ID, "cleanup releases the name for a new identity")
	pub, published, err := f.pubs.PublicationOf(f.ctx, "restricted")
	require.NoError(t, err)
	require.True(t, published)
	require.Equal(t, workflow.VisibilityDepartment, pub.Visibility)
	require.Equal(t, "secret", pub.Department)
	require.FileExists(t, filepath.Join(f.base, "shared", "restricted", "workflow.json"))
}
