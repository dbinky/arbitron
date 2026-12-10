package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A raw file-reader call, or a visibility check on only the private manifest,
// leaks the restricted shared file in this fixture. Exercise each public sink.
func TestWorkflowFileVisibility_OrdinaryReads(t *testing.T) {
	ds, root := bootGroupAuthoringStack(t)
	admin := adminCtxForLocalUser(t, ds)
	require.NoError(t, ds.workflowSvc.WriteFile(admin, "group-child", "secret.md", []byte("DEPARTMENT-ONLY")))
	require.NoError(t, ds.workflowSvc.Publish(admin, "group-child", "restricted", workflow.VisibilityDepartment, "default"))
	outsider := identity.Identity{UserID: apiRegularUser, Role: identity.RoleUser, Departments: []string{"sales"}}
	member := identity.Identity{UserID: groupOtherUser, Role: identity.RoleUser, Departments: []string{"default"}}
	srv := newMCPServer(ds)

	check := func(t *testing.T, who identity.Identity, path, want string, status int) {
		t.Helper()
		router := apiRouterAs(t, ds, who)
		for _, query := range []string{"", "?result=json"} {
			rec := apiCall(t, router, http.MethodGet, "/api/v1/workflows/restricted/files/"+path+query, nil)
			assert.Equal(t, status, rec.Code, rec.Body.String())
			if status == http.StatusOK {
				if query == "" {
					assert.Equal(t, want, rec.Body.String())
				} else {
					assert.JSONEq(t, `{"workflow":"restricted","path":"`+path+`","content":"`+want+`"}`, rec.Body.String())
				}
			} else {
				assert.NotContains(t, rec.Body.String(), "DEPARTMENT-ONLY")
			}
		}
		res := callMCPTool(t, srv, libUserCtx(who), "workflow_read_file", map[string]any{"name": "restricted", "path": path})
		if status == http.StatusOK {
			require.False(t, res.IsError, mcpText(t, res))
			assert.Equal(t, want, mcpFileContent(t, res).Content)
		} else {
			require.True(t, res.IsError, mcpText(t, res))
			requireMCPCodedError(t, res, "NOT_FOUND", "file not found: "+path)
		}
		cli := serveArbRouter(t, ds, root, router)
		out, stderr, code := runArb(t, cli.URL, "", nil, "workflow", "files", "read", "restricted", path)
		if status == http.StatusOK {
			assert.Equal(t, arbcli.ExitOK, code, stderr)
			assert.Contains(t, out, `"content":"`+want+`"`)
		} else {
			assert.Equal(t, arbcli.ExitNotFound, code, stderr)
			assert.Empty(t, out)
			assert.Equal(t, "NOT_FOUND", decodeArbError(t, stderr).Code)
		}
	}

	t.Run("outsider", func(t *testing.T) { check(t, outsider, "secret.md", "", http.StatusNotFound) })
	t.Run("member", func(t *testing.T) { check(t, member, "secret.md", "DEPARTMENT-ONLY", http.StatusOK) })
	t.Run("admin override", func(t *testing.T) {
		check(t, identity.MustFromContext(admin), "secret.md", "DEPARTMENT-ONLY", http.StatusOK)
	})

	// Historical same-name scopes are legal read inputs, even though new writes
	// enforce global name uniqueness. A private manifest cannot authorize shared bytes.
	dir := filepath.Join(root, "users", outsider.UserID.String(), "restricted")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "workflow.json"), []byte(`{"name":"restricted","nodes":[],"edges":[]}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mine.md"), []byte("PRIVATE"), 0o600))
	t.Run("private shadow", func(t *testing.T) { check(t, outsider, "mine.md", "PRIVATE", http.StatusOK) })
	t.Run("private miss cannot authorize shared", func(t *testing.T) { check(t, outsider, "secret.md", "", http.StatusNotFound) })

	require.NoError(t, ds.workflowSvc.SetVisibility(admin, "restricted", workflow.VisibilityPublic, ""))
	t.Run("public fallback", func(t *testing.T) { check(t, outsider, "secret.md", "DEPARTMENT-ONLY", http.StatusOK) })
	t.Run("missing file", func(t *testing.T) { check(t, outsider, "absent.md", "", http.StatusNotFound) })
}
