package main

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/layout/layouttest"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Paired seam 2 (Area 5 administration ↔ Area 6 scoped content): a transfer
// whose registry commit succeeded but whose post-commit arrangement relocation
// failed leaves the source folder and its relocation intent for recovery. Until
// recovery removes it, the former owner's old private scope must not serve the
// moved workflow's ordinary files, on the exact (REST workflowScope) or
// effective (MCP/arb) read. After recovery the new owner reads them at the new
// scope.
func TestPairedAdminScope_FailedRelocationNeverLeaksOldScopeFiles(t *testing.T) {
	old := layoutRenderReviewerFactory
	t.Cleanup(func() { layoutRenderReviewerFactory = old })
	layoutRenderReviewerFactory = func(*config.Config, *slog.Logger) (layout.Renderer, layout.Reviewer, func(), error) {
		return layouttest.NewFakeRenderer(), layouttest.NewFakeReviewer(), nil, nil
	}
	e := newLayoutE2EEnv(t, layoutE2EOptions{})
	ds, _ := e.bootFastPoll(t)
	ctx := adminCtxForLocalUser(t, ds)
	const name, rel = "moved-private", "prompt.md"
	secret := []byte("moved private content")

	require.NoError(t, ds.workflowSvc.Create(ctx, name, layoutE2EWorkflow(name, "Moved")))
	require.NoError(t, ds.workflowSvc.WriteFile(ctx, name, rel, secret))
	oldPath := e.privatePath(name)
	layoutE2EWaitTerminal(t, ds, layoutE2ESavedRevision(t, oldPath))

	// Fail only the post-commit RelocateArrangements step.
	_, err := ds.db.Exec(`CREATE TRIGGER relocate_outage BEFORE UPDATE OF scope_kind,owner_id,workflow_name ON layout_revisions BEGIN SELECT RAISE(ABORT,'relocation outage'); END`)
	require.NoError(t, err)
	owner := uuid.New()
	require.NoError(t, ds.workflowSvc.TransferOwnership(ctx, name, owner), "identity committed; relocation is left to recovery")
	requireNotServed := func() {
		t.Helper()
		require.FileExists(t, filepath.Join(filepath.Dir(oldPath), rel), "precondition: the failed relocation left the source tree")
		exact, err := ds.workflowSvc.ReadFileExact(ctx, workflow.Private(localDefaultUser), name, rel)
		require.Error(t, err, "old private scope served %q after the transfer", exact)
		require.NotEqual(t, secret, exact)
		effective, err := ds.workflowSvc.ReadFile(ctx, name, rel)
		require.Error(t, err, "effective read served %q from the vacated scope", effective)
		require.NotEqual(t, secret, effective)
	}
	requireNotServed() // right after the transfer, before recovery has tried
	e.requireFailedPoll(t, "relocation outage")
	requireNotServed()

	_, err = ds.workflowSvc.ReadFileExact(ctx, workflow.Private(localDefaultUser), name, rel)
	require.ErrorIs(t, err, workflow.ErrMutationPending, "nothing may finish the relocation before the outage ends")
	_, err = ds.db.Exec("DROP TRIGGER relocate_outage")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := ds.workflowSvc.ReadFileExact(ctx, workflow.Private(localDefaultUser), name, rel)
		return err != nil && !errorsIsPending(err)
	}, 20*time.Second, 50*time.Millisecond, "recovery must finish the relocation")
	require.NoDirExists(t, filepath.Dir(oldPath))
	movedCtx := identity.WithIdentity(context.Background(), identity.Identity{UserID: owner, Role: identity.RoleAdmin})
	got, err := ds.workflowSvc.ReadFileExact(movedCtx, workflow.Private(owner), name, rel)
	require.NoError(t, err)
	require.Equal(t, secret, got)
}

func errorsIsPending(err error) bool { return errors.Is(err, workflow.ErrMutationPending) }

// G-38: the effective file listing (MCP/arb `workflow files list`) must settle
// each candidate scope like the content reads do. After a committed transfer
// whose relocation failed, the former owner's listing must not name the moved
// workflow's files from the vacated private scope.
func TestPairedAdminScope_FailedRelocationNeverListsOldScopeFiles(t *testing.T) {
	old := layoutRenderReviewerFactory
	t.Cleanup(func() { layoutRenderReviewerFactory = old })
	layoutRenderReviewerFactory = func(*config.Config, *slog.Logger) (layout.Renderer, layout.Reviewer, func(), error) {
		return layouttest.NewFakeRenderer(), layouttest.NewFakeReviewer(), nil, nil
	}
	e := newLayoutE2EEnv(t, layoutE2EOptions{})
	ds, _ := e.bootFastPoll(t)
	ctx := adminCtxForLocalUser(t, ds)
	const name, rel = "moved-listed", "secret-name.md"

	require.NoError(t, ds.workflowSvc.Create(ctx, name, layoutE2EWorkflow(name, "Moved")))
	require.NoError(t, ds.workflowSvc.WriteFile(ctx, name, rel, []byte("x")))
	oldPath := e.privatePath(name)
	layoutE2EWaitTerminal(t, ds, layoutE2ESavedRevision(t, oldPath))
	before, err := ds.workflowSvc.ListFiles(ctx, name)
	require.NoError(t, err)
	require.Contains(t, before, rel, "precondition: the owner lists the file before the transfer")

	_, err = ds.db.Exec(`CREATE TRIGGER relocate_outage BEFORE UPDATE OF scope_kind,owner_id,workflow_name ON layout_revisions BEGIN SELECT RAISE(ABORT,'relocation outage'); END`)
	require.NoError(t, err)
	owner := uuid.New()
	require.NoError(t, ds.workflowSvc.TransferOwnership(ctx, name, owner), "identity committed; relocation is left to recovery")
	requireNotListed := func() {
		t.Helper()
		require.FileExists(t, filepath.Join(filepath.Dir(oldPath), rel), "precondition: the failed relocation left the source tree")
		listed, err := ds.workflowSvc.ListFiles(ctx, name)
		require.Error(t, err, "effective listing named %v from the vacated scope", listed)
		require.NotContains(t, listed, rel)
		exactListed, err := ds.workflowSvc.ListFilesExact(ctx, workflow.Private(localDefaultUser), name)
		require.Error(t, err, "exact listing named %v from the vacated scope", exactListed)
	}
	requireNotListed() // right after the transfer, before recovery has tried
	e.requireFailedPoll(t, "relocation outage")
	requireNotListed()

	_, err = ds.workflowSvc.ListFiles(ctx, name)
	require.ErrorIs(t, err, workflow.ErrMutationPending, "nothing may finish the relocation before the outage ends")
	_, err = ds.db.Exec("DROP TRIGGER relocate_outage")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := ds.workflowSvc.ListFiles(ctx, name)
		return err != nil && !errorsIsPending(err)
	}, 20*time.Second, 50*time.Millisecond, "recovery must finish the relocation")
	require.NoDirExists(t, filepath.Dir(oldPath))
	movedCtx := identity.WithIdentity(context.Background(), identity.Identity{UserID: owner, Role: identity.RoleAdmin})
	got, err := ds.workflowSvc.ListFiles(movedCtx, name)
	require.NoError(t, err)
	require.Contains(t, got, rel)
}
