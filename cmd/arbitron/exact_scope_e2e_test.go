package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
)

// writeSharedGroupChild shadows the default user's private "group-child" with
// a same-name shared copy that carries a shared-only file.
func writeSharedGroupChild(t *testing.T, workspaceDir string) {
	t.Helper()
	dir := filepath.Join(workspaceDir, "shared", "group-child")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "workflow.json"), []byte(`{
  "name": "group-child",
  "description": "shared copy",
  "inputs": [],
  "nodes": [{"id": "s1", "type": "transform", "entrypoint": true, "config": {}}],
  "edges": []
}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "shared-only.md"), []byte("shared text"), 0o644))
}

func TestExactScopeE2E_ShadowedSharedCopyThroughRealRouter(t *testing.T) {
	ds, workspaceDir := bootGroupAuthoringStack(t)
	writeSharedGroupChild(t, workspaceDir)
	router := apiRouterLocal(t, ds)

	desc := func(target string) string {
		rec := apiCall(t, router, http.MethodGet, target, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return apiJSON[map[string]any](t, rec)["description"].(string)
	}
	assert.Equal(t, "child", desc("/api/v1/workflows/group-child"), "effective read: private first")
	assert.Equal(t, "shared copy", desc("/api/v1/workflows/group-child?workflowScope=shared"))

	rec := apiCall(t, router, http.MethodGet, "/api/v1/workflows/group-child/files?workflowScope=shared", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, apiJSON[[]string](t, rec), "shared-only.md")

	rec = apiCall(t, router, http.MethodGet, "/api/v1/workflows/group-child/files/shared-only.md?result=json&workflowScope=shared", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.FileContent{Workflow: "group-child", Path: "shared-only.md", Scope: "shared", Content: "shared text"},
		apiJSON[apidto.FileContent](t, rec))
}

func TestExactScopeE2E_OtherUsersPrivateIsNotFound(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	// hidden-child exists only in groupOtherUser's private space.
	for name, router := range map[string]http.Handler{
		"regular user": apiRouterAs(t, ds, apiRegular(apiRegularUser)),
		"local admin":  apiRouterLocal(t, ds),
	} {
		for _, target := range []string{
			"/api/v1/workflows/hidden-child?workflowScope=private",
			"/api/v1/workflows/hidden-child?workflowScope=shared",
			"/api/v1/workflows/hidden-child/files?workflowScope=private",
			"/api/v1/workflows/hidden-child/files/workflow.json?result=json&workflowScope=private",
		} {
			rec := apiCall(t, router, http.MethodGet, target, nil)
			assert.Equal(t, http.StatusNotFound, rec.Code, "%s %s: %s", name, target, rec.Body.String())
		}
	}
}
