package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/schedule"
)

func TestCanonicalE2E_WorkflowFileRoundTrip(t *testing.T) {
	ds, workspaceDir := bootGroupAuthoringStack(t)
	router := apiRouterLocal(t, ds)
	onDisk := filepath.Join(workspaceDir, "users", localDefaultUser.String(), "group-child", "notes.md")

	rec := apiCall(t, router, http.MethodPut, "/api/v1/workflows/group-child/files/notes.md?result=json", []byte("n1"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.FileMutationResult{Status: "written", Name: "group-child", Path: "notes.md"}, apiJSON[apidto.FileMutationResult](t, rec))
	got, err := os.ReadFile(onDisk)
	require.NoError(t, err)
	assert.Equal(t, "n1", string(got))

	rec = apiCall(t, router, http.MethodGet, "/api/v1/workflows/group-child/files/notes.md?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.FileContent{Workflow: "group-child", Path: "notes.md", Content: "n1"}, apiJSON[apidto.FileContent](t, rec))

	rec = apiCall(t, router, http.MethodDelete, "/api/v1/workflows/group-child/files/notes.md?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"deleted","name":"group-child","path":"notes.md"}`, rec.Body.String())
	assert.NoFileExists(t, onDisk)

	// Legacy wire through the same composition.
	rec = apiCall(t, router, http.MethodPut, "/api/v1/workflows/group-child/files/notes.md", []byte("n2"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"written"}`, rec.Body.String())
	rec = apiCall(t, router, http.MethodDelete, "/api/v1/workflows/group-child/files/notes.md", nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Empty(t, rec.Body.String())
}

func TestCanonicalE2E_WorkflowDelete(t *testing.T) {
	ds, workspaceDir := bootGroupAuthoringStack(t)

	regular := apiRouterAs(t, ds, apiRegular(apiRegularUser))
	rec := apiCall(t, regular, http.MethodDelete, "/api/v1/workflows/group-child?result=json", nil)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.DirExists(t, filepath.Join(workspaceDir, "users", localDefaultUser.String(), "group-child"))

	rec = apiCall(t, apiRouterLocal(t, ds), http.MethodDelete, "/api/v1/workflows/group-child?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.WorkflowLifecycleResult{Status: "deleted", Name: "group-child"}, apiJSON[apidto.WorkflowLifecycleResult](t, rec))
	assert.NoDirExists(t, filepath.Join(workspaceDir, "users", localDefaultUser.String(), "group-child"))
}

func TestCanonicalE2E_ScheduleDelete(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	ctx := adminCtxForLocalUser(t, ds)
	sched, err := ds.scheduleSvc.Create(ctx, schedule.CreateInput{
		WorkflowName: "group-child",
		CronExpr:     "0 9 * * *",
		Variables:    map[string]any{"topic": "canonical"},
		Enabled:      false,
	})
	require.NoError(t, err)

	rec := apiCall(t, apiRouterAs(t, ds, apiRegular(apiRegularUser)), http.MethodDelete, "/api/v1/schedules/"+sched.ID.String()+"?result=json", nil)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	_, err = ds.scheduleSvc.Get(ctx, sched.ID)
	require.NoError(t, err, "a refused delete keeps the schedule")

	rec = apiCall(t, apiRouterLocal(t, ds), http.MethodDelete, "/api/v1/schedules/"+sched.ID.String()+"?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.IDStatusResult{Status: "deleted", ID: sched.ID.String()}, apiJSON[apidto.IDStatusResult](t, rec))
	_, err = ds.scheduleSvc.Get(ctx, sched.ID)
	require.ErrorIs(t, err, schedule.ErrNotFound)
}

// Token routes follow README decision DEP-TOKEN-POLICY; this only pins
// the canonical counterpart of the existing revoke route.
func TestCanonicalE2E_TokenRevoke(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	owner := identity.Identity{UserID: localDefaultUser, Username: "local", Role: identity.RoleAdmin, Departments: []string{"default"}}
	ownerCtx := identity.WithIdentity(context.Background(), owner)
	_, tok, err := ds.tokenSvc.Mint(ownerCtx, "ci")
	require.NoError(t, err)

	rec := apiCall(t, apiRouterAs(t, ds, apiRegular(apiRegularUser)), http.MethodDelete, "/api/v1/tokens/"+tok.ID.String()+"?result=json", nil)
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	toks, err := ds.tokenSvc.List(ownerCtx)
	require.NoError(t, err)
	require.Len(t, toks, 1, "another user cannot revoke the token")

	rec = apiCall(t, apiRouterAs(t, ds, owner), http.MethodDelete, "/api/v1/tokens/"+tok.ID.String()+"?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.IDStatusResult{Status: "revoked", ID: tok.ID.String()}, apiJSON[apidto.IDStatusResult](t, rec))
	toks, err = ds.tokenSvc.List(ownerCtx)
	require.NoError(t, err)
	assert.Empty(t, toks)
}
