package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/layout/layouttest"
	"github.com/arbitron/arbitron/domain/workflow"
)

// G-39 (paired seam 2, Area 5 administration ↔ Area 6 scoped content): after a
// successful rename, transfer and publish, the real router reads the moved
// workflow at its new scope (canonical GET with a matching arrangement
// revision, file list, file content) and answers 404 at the vacated one, and
// the effective read through WorkflowReadService.Read agrees. Publish keeps its
// private source by design (service_revision_copy.go:publishRevision).
func TestPairedAdminScope_MovedWorkflowReadsAtOldAndNewScopes(t *testing.T) {
	old := layoutRenderReviewerFactory
	t.Cleanup(func() { layoutRenderReviewerFactory = old })
	layoutRenderReviewerFactory = func(*config.Config, *slog.Logger) (layout.Renderer, layout.Reviewer, func(), error) {
		return layouttest.NewFakeRenderer(), layouttest.NewFakeReviewer(), nil, nil
	}
	e := newLayoutE2EEnv(t, layoutE2EOptions{})
	ds, _ := e.boot(t)
	ctx := adminCtxForLocalUser(t, ds)
	local := apiRouterLocal(t, ds)
	const rel = "prompt.md"

	seed := func(t *testing.T, name string) []byte {
		t.Helper()
		content := []byte("content of " + name)
		require.NoError(t, ds.workflowSvc.Create(ctx, name, layoutE2EWorkflow(name, "Moved")))
		require.NoError(t, ds.workflowSvc.WriteFile(ctx, name, rel, content))
		layoutE2EWaitTerminal(t, ds, layoutE2ESavedRevision(t, e.privatePath(name)))
		return content
	}

	t.Run("rename", func(t *testing.T) {
		const from, to = "move-rename-from", "move-rename-to"
		content := seed(t, from)
		require.NoError(t, ds.workflowSvc.Rename(ctx, from, to))
		require.NoDirExists(t, filepath.Dir(e.privatePath(from)))

		assertScopeVacated(t, local, from, "private")
		assertScopeServes(t, local, to, "private", rel, content, e.privatePath(to))
		assertEffectiveRead(t, ds, ctx, to, e.privatePath(to))
		assertEffectiveAbsent(t, ds, ctx, from)
	})

	t.Run("transfer", func(t *testing.T) {
		const name = "move-transfer"
		content := seed(t, name)
		owner := uuid.New()
		require.NoError(t, ds.workflowSvc.TransferOwnership(ctx, name, owner))
		require.NoDirExists(t, filepath.Dir(e.privatePath(name)))
		newPath := filepath.Join(e.workspaceDir, "users", owner.String(), name, "workflow.json")

		assertScopeVacated(t, local, name, "private")
		assertEffectiveAbsent(t, ds, ctx, name)
		ownerID := identity.Identity{UserID: owner, Username: "new-owner", Role: identity.RoleAdmin, Departments: []string{"default"}}
		assertScopeServes(t, apiRouterAs(t, ds, ownerID), name, "private", rel, content, newPath)
		assertEffectiveRead(t, ds, identity.WithIdentity(context.Background(), ownerID), name, newPath)
	})

	t.Run("publish keeps its private source", func(t *testing.T) {
		const src, pub = "move-publish-src", "move-publish-pub"
		content := seed(t, src)
		require.NoError(t, ds.workflowSvc.Publish(ctx, src, pub, workflow.VisibilityPublic, ""))

		assertScopeServes(t, local, pub, "shared", rel, content, e.sharedPath(pub))
		assertScopeVacated(t, local, pub, "private")
		assertScopeServes(t, local, src, "private", rel, content, e.privatePath(src))
		assertScopeVacated(t, local, src, "shared")
		assertEffectiveRead(t, ds, ctx, pub, e.sharedPath(pub))
		assertEffectiveRead(t, ds, ctx, src, e.privatePath(src))
	})
}

// assertScopeServes reads name at exactly scope through the real router: the
// canonical GET carries an arrangement for the manifest's own saved revision,
// and the file list and file content match what was written.
func assertScopeServes(t *testing.T, h http.Handler, name, scope, rel string, content []byte, manifestPath string) {
	t.Helper()
	q := "workflowScope=" + url.QueryEscape(scope)
	want := layoutE2ESavedRevision(t, manifestPath)

	rec := apiCall(t, h, http.MethodGet, "/api/v1/workflows/"+name+"?result=json&"+q, nil)
	require.Equal(t, http.StatusOK, rec.Code, "GET %s at %s: %s", name, scope, rec.Body.String())
	body := apiJSON[map[string]any](t, rec)
	assert.Equal(t, name, body["name"])
	arrangement, ok := body["arrangement"].(map[string]any)
	require.True(t, ok, "arrangement missing: %s", rec.Body.String())
	assert.Equal(t, want, arrangement["savedRevision"], "arrangement revision must match the manifest at %s", scope)

	rec = apiCall(t, h, http.MethodGet, "/api/v1/workflows/"+name+"/files?"+q, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, apiJSON[[]string](t, rec), rel)

	rec = apiCall(t, h, http.MethodGet, "/api/v1/workflows/"+name+"/files/"+rel+"?result=json&"+q, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.FileContent{Workflow: name, Path: rel, Scope: scope, Content: string(content)},
		apiJSON[apidto.FileContent](t, rec))
}

// assertScopeVacated requires 404 for the manifest, file list and file content
// of name at exactly scope.
func assertScopeVacated(t *testing.T, h http.Handler, name, scope string) {
	t.Helper()
	q := "workflowScope=" + url.QueryEscape(scope)
	for _, target := range []string{
		"/api/v1/workflows/" + name + "?result=json&" + q,
		"/api/v1/workflows/" + name + "/files?" + q,
		"/api/v1/workflows/" + name + "/files/prompt.md?result=json&" + q,
	} {
		rec := apiCall(t, h, http.MethodGet, target, nil)
		assert.Equal(t, http.StatusNotFound, rec.Code, "%s: %s", target, rec.Body.String())
	}
}

// assertEffectiveRead reads name through the effective (unscoped) read service
// and requires the manifest on disk with an arrangement for its revision.
func assertEffectiveRead(t *testing.T, ds *domainStack, ctx context.Context, name, manifestPath string) {
	t.Helper()
	wf, view, err := ds.workflowRead.Read(ctx, name, nil)
	require.NoError(t, err)
	assert.Equal(t, name, wf.Name)
	want := layoutE2ESavedRevision(t, manifestPath)
	assert.Equal(t, want, wf.SavedRevision())
	assert.Equal(t, want, view.SavedRevision)
	_, err = os.Stat(manifestPath)
	require.NoError(t, err)
}

func assertEffectiveAbsent(t *testing.T, ds *domainStack, ctx context.Context, name string) {
	t.Helper()
	_, _, err := ds.workflowRead.Read(ctx, name, nil)
	require.ErrorIs(t, err, workflow.ErrNotFound)
}
