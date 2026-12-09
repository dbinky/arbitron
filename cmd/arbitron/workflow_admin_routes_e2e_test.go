package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
)

const restBranchesManifest = `{"name":%q,"description":"authored through REST","author":"e2e","inputs":[],
 "nodes":[
  {"id":"a1","type":"transform","config":{"operations":[{"variable":"a","operation":"set","value":1}]}},
  {"id":"b1","type":"transform","config":{"operations":[{"variable":"b","operation":"set","value":2}]}},
  {"id":"done","type":"transform","config":{"operations":[{"variable":"ok","operation":"set","value":true}]}},
  {"id":"failed","type":"transform","config":{"operations":[{"variable":"ok","operation":"set","value":false}]}}
 ],"edges":[]}`

const restFanoutGroup = `{"label":"Fan out","entrypoint":true,
 "config":{"form":"branches","tasks":[{"key":"second","entry":"b1"},{"key":"first","entry":"a1"}],
   "completionRule":"first_success","unfinishedBehavior":"cancel_unfinished","gatherMode":"results"},
 "successTarget":"done","failureTarget":"failed"}`

func createRESTBranches(t *testing.T, ctx context.Context, ds *domainStack, name string) {
	t.Helper()
	var wf workflow.Workflow
	require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(restBranchesManifest, name)), &wf))
	require.NoError(t, ds.workflowSvc.Create(ctx, name, &wf))
}

func storedWorkflowAt(t *testing.T, path string) workflow.Workflow {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var wf workflow.Workflow
	require.NoError(t, json.Unmarshal(data, &wf))
	return wf
}

func workflowHasNode(wf workflow.Workflow, id string) bool {
	for _, n := range wf.Nodes {
		if n.ID == id {
			return true
		}
	}
	return false
}

func workflowArchivedFlag(t *testing.T, ds *domainStack, name string) int {
	t.Helper()
	var archived int
	require.NoError(t, ds.db.QueryRow("SELECT archived FROM workflow_identity WHERE name = ?", name).Scan(&archived))
	return archived
}

func TestWorkflowAdminRoutes_HTTPDepsCarryAuditService(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	require.NotNil(t, ds.auditSvc)
	assert.Same(t, ds.auditSvc, ds.httpDeps().AuditSvc)
}

func TestWorkflowAdminRoutes_LifecycleThroughRealRouter(t *testing.T) {
	e := newLayoutE2EEnv(t, layoutE2EOptions{})
	ds, _ := e.boot(t)
	ctx := adminCtxForLocalUser(t, ds)
	h := apiRouterLocal(t, ds)
	require.NoError(t, ds.workflowSvc.Create(ctx, "life-src", layoutE2EWorkflow("life-src", "Lifecycle")))
	layoutE2EWaitTerminal(t, ds, layoutE2ESavedRevision(t, e.privatePath("life-src")))

	call := func(target, body string, want apidto.WorkflowLifecycleResult) {
		t.Helper()
		var b []byte
		if body != "" {
			b = []byte(body)
		}
		rec := apiCall(t, h, http.MethodPost, target, b)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, want, apiJSON[apidto.WorkflowLifecycleResult](t, rec))
	}

	call("/api/v1/workflows/life-src/rename", `{"newName":"life-main"}`, apidto.WorkflowLifecycleResult{Status: "renamed", Name: "life-main"})
	require.NoFileExists(t, e.privatePath("life-src"))
	main := layoutE2EManifest(t, e.privatePath("life-main"))
	layoutE2EWaitTerminal(t, ds, main.SavedRevision())

	call("/api/v1/workflows/life-main/duplicate", `{"newName":"life-copy"}`, apidto.WorkflowLifecycleResult{Status: "duplicated", Name: "life-copy"})
	copied := layoutE2EManifest(t, e.privatePath("life-copy"))
	assert.NotEqual(t, main.ID, copied.ID, "SINK: the duplicate carries its own identity")
	layoutE2EWaitTerminal(t, ds, copied.SavedRevision())

	call("/api/v1/workflows/life-main/archive", "", apidto.WorkflowLifecycleResult{Status: "archived", Name: "life-main"})
	assert.Equal(t, 1, workflowArchivedFlag(t, ds, "life-main"), "SINK: the registry row is archived")
	rec := apiCall(t, h, http.MethodGet, "/api/v1/workflows/life-main/audit", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	actions := []string{}
	for _, ev := range apiJSON[[]apidto.AuditEvent](t, rec) {
		assert.Equal(t, "life-main", ev.Target)
		actions = append(actions, ev.Action)
	}
	assert.Contains(t, actions, "workflow.archive", "SINK: the archive audit row is readable through REST")

	call("/api/v1/workflows/life-main/unarchive", `{}`, apidto.WorkflowLifecycleResult{Status: "unarchived", Name: "life-main"})
	assert.Equal(t, 0, workflowArchivedFlag(t, ds, "life-main"))

	require.NoError(t, ds.workflowSvc.Publish(ctx, "life-copy", "life-shared", workflow.VisibilityPublic, ""))
	layoutE2EWaitTerminal(t, ds, layoutE2ESavedRevision(t, e.sharedPath("life-shared")))
	call("/api/v1/workflows/life-shared/unpublish", "", apidto.WorkflowLifecycleResult{Status: "unpublished", Name: "life-shared"})
	_, published, err := ds.publishedRepo.PublicationOf(context.Background(), "life-shared")
	require.NoError(t, err)
	assert.False(t, published, "SINK: the publication row is gone")

	owner := uuid.New()
	call("/api/v1/workflows/life-main/transfer", `{"newOwner":"`+owner.String()+`"}`,
		apidto.WorkflowLifecycleResult{Status: "ownership_transferred", Name: "life-main", NewOwner: owner.String()})
	assert.FileExists(t, filepath.Join(e.workspaceDir, "users", owner.String(), "life-main", "workflow.json"), "SINK: the folder moved")
	assert.NoFileExists(t, e.privatePath("life-main"))
}

func TestWorkflowAdminRoutes_RegularUserRefusedAtService(t *testing.T) {
	ds, workspaceDir := bootGroupAuthoringStack(t)
	ctx := adminCtxForLocalUser(t, ds)
	h := apiRouterAs(t, ds, apiRegular(apiRegularUser))
	path := filepath.Join(privateDir(workspaceDir, "group-child"), "workflow.json")
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	for _, op := range []struct{ target, body string }{
		{"/api/v1/workflows/group-child/rename", `{"newName":"stolen"}`},
		{"/api/v1/workflows/group-child/duplicate", `{"newName":"stolen-copy"}`},
		{"/api/v1/workflows/group-child/unpublish", ``},
		{"/api/v1/workflows/group-child/archive", ``},
		{"/api/v1/workflows/group-child/unarchive", ``},
		{"/api/v1/workflows/group-child/transfer", `{"newOwner":"` + apiRegularUser.String() + `"}`},
	} {
		var body []byte
		if op.body != "" {
			body = []byte(op.body)
		}
		rec := apiCall(t, h, http.MethodPost, op.target, body)
		assert.Equal(t, http.StatusForbidden, rec.Code, "%s: %s", op.target, rec.Body.String())
		assert.Equal(t, "FORBIDDEN", apiJSON[map[string]string](t, rec)["code"])
	}
	rec := apiCall(t, h, http.MethodGet, "/api/v1/workflows/group-child/audit", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after, "SINK: the definition is untouched")
	assert.NoDirExists(t, privateDir(workspaceDir, "stolen"))
	assert.NoDirExists(t, filepath.Join(workspaceDir, "users", apiRegularUser.String(), "group-child"))
	events, err := ds.auditSvc.ListByTarget(ctx, "group-child")
	require.NoError(t, err)
	for _, ev := range events {
		assert.NotContains(t, []string{"workflow.rename", "workflow.duplicate", "workflow.unpublish", "workflow.archive", "workflow.unarchive", "workflow.transfer_ownership"}, ev.Action)
	}
}

func TestWorkflowAdminRoutes_GroupsThroughRealRouter(t *testing.T) {
	ds, workspaceDir := bootGroupAuthoringStack(t)
	ctx := adminCtxForLocalUser(t, ds)
	h := apiRouterLocal(t, ds)
	createRESTBranches(t, ctx, ds, "rest-branches")
	path := filepath.Join(privateDir(workspaceDir, "rest-branches"), "workflow.json")

	rec := apiCall(t, h, http.MethodPut, "/api/v1/workflows/rest-branches/groups/fan%2Dout", []byte(restFanoutGroup))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	view := apiJSON[apidto.GroupView](t, rec)
	assert.Equal(t, "fan-out", view.NodeID)
	assert.Equal(t, map[string][]string{"second": {"b1"}, "first": {"a1"}}, view.Bodies)
	stored := storedWorkflowAt(t, path)
	require.True(t, workflowHasNode(stored, "fan-out"), "SINK: the group node is on disk")
	assert.Contains(t, stored.Edges, workflow.Edge{Source: "fan-out", Target: "done", Output: "success"})

	rec = apiCall(t, h, http.MethodGet, "/api/v1/workflows/rest-branches/groups", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	list := apiJSON[[]apidto.GroupView](t, rec)
	require.Len(t, list, 1)
	assert.Equal(t, "fan-out", list[0].NodeID)

	rec = apiCall(t, h, http.MethodGet, "/api/v1/workflows/rest-branches/groups/fan%2Dout", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = apiCall(t, h, http.MethodDelete, "/api/v1/workflows/rest-branches/groups/fan%2Dout", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"b1", "a1", "done", "failed"}, apiJSON[apidto.GroupDeleteResult](t, rec).RetainedNodes)
	assert.False(t, workflowHasNode(storedWorkflowAt(t, path), "fan-out"), "SINK: the group node is removed on disk")

	rec = apiCall(t, h, http.MethodGet, "/api/v1/workflows/legacy-orphan/groups/fan", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	legacy := apiJSON[apidto.GroupView](t, rec)
	assert.Equal(t, "fan", legacy.NodeID)
	assert.Equal(t, "done", legacy.SuccessTarget)
	assert.Equal(t, "failed", legacy.FailureTarget)
}

func TestWorkflowAdminRoutes_GroupsRegularUsers(t *testing.T) {
	ds, workspaceDir := bootGroupAuthoringStack(t)
	adminCtx := adminCtxForLocalUser(t, ds)
	createRESTBranches(t, adminCtx, ds, "rest-branches")
	// A regular user's private workflow needs its user row, as in
	// cmd/arbitron/layout_query_failure_boundaries_test.go (ds.userRepo.Create).
	require.NoError(t, ds.userRepo.Create(adminCtx, &instance.User{ID: groupOtherUser, Username: "group-other", Role: identity.RoleUser}))
	other := apiRegular(groupOtherUser)
	otherCtx := identity.WithIdentity(context.Background(), other)
	createRESTBranches(t, otherCtx, ds, "other-branches")
	h := apiRouterAs(t, ds, other)

	rec := apiCall(t, h, http.MethodPut, "/api/v1/workflows/other-branches/groups/fan-out", []byte(restFanoutGroup))
	require.Equal(t, http.StatusOK, rec.Code, "the owner may author groups: %s", rec.Body.String())
	ownPath := filepath.Join(workspaceDir, "users", groupOtherUser.String(), "other-branches", "workflow.json")
	assert.True(t, workflowHasNode(storedWorkflowAt(t, ownPath), "fan-out"), "SINK: the owner's group is on disk")

	adminPath := filepath.Join(privateDir(workspaceDir, "rest-branches"), "workflow.json")
	before, err := os.ReadFile(adminPath)
	require.NoError(t, err)
	rec = apiCall(t, h, http.MethodGet, "/api/v1/workflows/rest-branches/groups", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	rec = apiCall(t, h, http.MethodPut, "/api/v1/workflows/rest-branches/groups/fan-out", []byte(restFanoutGroup))
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	after, err := os.ReadFile(adminPath)
	require.NoError(t, err)
	assert.Equal(t, before, after, "SINK: another user's private workflow is untouched")
	_, err = ds.workflowSvc.ListGroups(otherCtx, "rest-branches")
	assert.ErrorIs(t, err, workflow.ErrNotFound, "visibility is enforced by the service")
}
