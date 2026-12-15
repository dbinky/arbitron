package http_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/filesystem"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// newCanonicalRouter builds the production router over a real filesystem
// workflow repo, library store and scoped reader in a temp workspace.
func newCanonicalRouter(t *testing.T) (http.Handler, string) {
	t.Helper()
	root := t.TempDir()
	repo := filesystem.NewWorkflowRepo(root)
	reader := filesystem.NewFileReader(root)
	svc := workflow.NewWorkflowService(repo, nil)
	svc.SetLibraryStore(filesystem.NewLibraryStore(root))
	svc.SetScopedFileReader(reader)
	router := adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{
		Config:      &config.Config{},
		Workflows:   repo,
		WorkflowSvc: svc,
		FileReader:  reader,
	})
	return router, root
}

// seedScopedWorkflow writes name/workflow.json (with description) plus files
// into the given scope root and returns the workflow directory.
func seedScopedWorkflow(t *testing.T, root string, scope workflow.Scope, name, description string, files map[string]string) string {
	t.Helper()
	base := filepath.Join(root, "shared")
	if scope.Kind == workflow.ScopePrivate {
		base = filepath.Join(root, "users", scope.OwnerID.String())
	}
	dir := filepath.Join(base, name)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	manifest := fmt.Sprintf(`{"name":%q,"description":%q,"inputs":[],"nodes":[{"id":"n1","type":"transform","entrypoint":true,"config":{}}],"edges":[]}`, name, description)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "workflow.json"), []byte(manifest), 0o644))
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
	}
	return dir
}

func TestCanonicalFiles_ReadJSONAndRawAgree(t *testing.T) {
	router, root := newCanonicalRouter(t)
	seedScopedWorkflow(t, root, workflow.Private(restUser.UserID), "wf", "d", map[string]string{"prompt.md": "hello"})

	raw := restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/wf/files/prompt.md", nil)
	require.Equal(t, http.StatusOK, raw.Code, raw.Body.String())
	assert.Equal(t, "application/octet-stream", raw.Header().Get("Content-Type"))
	assert.Equal(t, "hello", raw.Body.String())

	rec := restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/wf/files/prompt.md?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	assert.JSONEq(t, `{"workflow":"wf","path":"prompt.md","content":"hello"}`, rec.Body.String())
}

func TestCanonicalFiles_UnsupportedResultValueChangesNothing(t *testing.T) {
	router, root := newCanonicalRouter(t)
	dir := seedScopedWorkflow(t, root, workflow.Private(restAdmin.UserID), "wf", "d", map[string]string{"keep.md": "k"})

	for _, c := range []struct {
		method, target string
		body           []byte
	}{
		{http.MethodGet, "/api/v1/workflows/wf/files/keep.md?result=xml", nil},
		{http.MethodPut, "/api/v1/workflows/wf/files/new.md?result=xml", []byte("n")},
		{http.MethodDelete, "/api/v1/workflows/wf/files/keep.md?result=xml", nil},
		{http.MethodDelete, "/api/v1/workflows/wf?result=xml", nil},
		{http.MethodPut, "/api/v1/workflows/wf/files/new.md?result=", []byte("n")},
	} {
		rec := restDo(t, restAs(router, restAdmin), c.method, c.target, c.body)
		require.Equal(t, http.StatusBadRequest, rec.Code, "%s %s: %s", c.method, c.target, rec.Body.String())
		e := libErr(t, rec)
		assert.Equal(t, "BAD_REQUEST", e.Code)
		assert.Contains(t, e.Error, "unsupported result value: ")
	}
	assert.NoFileExists(t, filepath.Join(dir, "new.md"), "refused before the write")
	assert.FileExists(t, filepath.Join(dir, "keep.md"), "refused before the delete")
	assert.DirExists(t, dir, "refused before the workflow delete")
}

func TestCanonicalFiles_WriteDeleteJSON(t *testing.T) {
	router, root := newCanonicalRouter(t)
	dir := seedScopedWorkflow(t, root, workflow.Private(restUser.UserID), "wf", "d", nil)

	rec := restDo(t, restAs(router, restUser), http.MethodPut, "/api/v1/workflows/wf/files/notes.md?result=json", []byte("n1"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.FileMutationResult{Status: "written", Name: "wf", Path: "notes.md"}, restJSON[apidto.FileMutationResult](t, rec))
	got, err := os.ReadFile(filepath.Join(dir, "notes.md"))
	require.NoError(t, err)
	assert.Equal(t, "n1", string(got))

	rec = restDo(t, restAs(router, restUser), http.MethodDelete, "/api/v1/workflows/wf/files/notes.md?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"deleted","name":"wf","path":"notes.md"}`, rec.Body.String())
	assert.NoFileExists(t, filepath.Join(dir, "notes.md"))
}

func TestCanonicalFiles_LegacyWireUnchanged(t *testing.T) {
	router, root := newCanonicalRouter(t)
	dir := seedScopedWorkflow(t, root, workflow.Private(restUser.UserID), "wf", "d", map[string]string{"prompt.md": "hello"})

	rec := restDo(t, restAs(router, restUser), http.MethodPut, "/api/v1/workflows/wf/files/notes.md", []byte("n"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"written"}`, rec.Body.String())

	rec = restDo(t, restAs(router, restUser), http.MethodDelete, "/api/v1/workflows/wf/files/notes.md", nil)
	require.Equal(t, http.StatusNoContent, rec.Code)
	assert.Empty(t, rec.Body.String())
	assert.NoFileExists(t, filepath.Join(dir, "notes.md"))

	rec = restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/wf/files/prompt.md", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/octet-stream", rec.Header().Get("Content-Type"))
	assert.Equal(t, "hello", rec.Body.String())
}

func TestCanonicalFiles_ForbiddenUserCannotWriteAnothersWorkflow(t *testing.T) {
	router, root := newCanonicalRouter(t)
	dir := seedScopedWorkflow(t, root, workflow.Private(restUser.UserID), "wf", "d", nil)
	adminDir := seedScopedWorkflow(t, root, workflow.Private(restAdmin.UserID), "admin-wf", "d", nil)

	// Writes always target the caller's own private scope (service rule).
	rec := restDo(t, restAs(router, restOther), http.MethodPut, "/api/v1/workflows/wf/files/x.md?result=json", []byte("x"))
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	assert.NoFileExists(t, filepath.Join(dir, "x.md"))

	rec = restDo(t, restAs(router, restAdmin), http.MethodPut, "/api/v1/workflows/admin-wf/files/x.md?result=json", []byte("x"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.FileExists(t, filepath.Join(adminDir, "x.md"))
}

func TestCanonicalLibrary_JSONResults(t *testing.T) {
	router, root := newCanonicalRouter(t)

	rec := restDo(t, restAs(router, restUser), http.MethodPut, "/api/v1/workflows/@lib/files/n.md?result=json", []byte("lib text"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"written","name":"@lib","path":"n.md","scope":"private"}`, rec.Body.String())

	rec = restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/%40lib/files/n.md?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"workflow":"@lib","path":"n.md","content":"lib text"}`, rec.Body.String(), "default read omits scope")

	rec = restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/@lib/files/n.md?result=json&scope=private", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.FileContent{Workflow: "@lib", Path: "n.md", Scope: "private", Content: "lib text"}, restJSON[apidto.FileContent](t, rec))

	rec = restDo(t, restAs(router, restUser), http.MethodPut, "/api/v1/workflows/@lib/files/s.md?result=json&scope=shared", []byte("s"))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.NoFileExists(t, filepath.Join(root, "shared", "_lib", "s.md"))

	rec = restDo(t, restAs(router, restAdmin), http.MethodPut, "/api/v1/workflows/@lib/files/s.md?result=json&scope=shared", []byte("s"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"written","name":"@lib","path":"s.md","scope":"shared"}`, rec.Body.String())

	rec = restDo(t, restAs(router, restUser), http.MethodDelete, "/api/v1/workflows/@lib/files/n.md?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"deleted","name":"@lib","path":"n.md","scope":"private"}`, rec.Body.String())
	assert.NoFileExists(t, filepath.Join(root, "users", restUser.UserID.String(), "_lib", "n.md"))
}

func TestCanonicalWorkflowDelete_AdminJSONRegularForbidden(t *testing.T) {
	router, root := newCanonicalRouter(t)
	gone := seedScopedWorkflow(t, root, workflow.Private(restAdmin.UserID), "gone-wf", "d", nil)
	legacy := seedScopedWorkflow(t, root, workflow.Private(restAdmin.UserID), "legacy-wf", "d", nil)
	mine := seedScopedWorkflow(t, root, workflow.Private(restUser.UserID), "user-wf", "d", nil)

	rec := restDo(t, restAs(router, restAdmin), http.MethodDelete, "/api/v1/workflows/gone-wf?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.WorkflowLifecycleResult{Status: "deleted", Name: "gone-wf"}, restJSON[apidto.WorkflowLifecycleResult](t, rec))
	assert.NoDirExists(t, gone)

	rec = restDo(t, restAs(router, restAdmin), http.MethodDelete, "/api/v1/workflows/legacy-wf", nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Empty(t, rec.Body.String())
	assert.NoDirExists(t, legacy)

	// Workflow delete is admin-only in the service (deleteWorkflow → requireAdmin),
	// even for the owner of the private workflow.
	for _, who := range []identity.Identity{restUser, restOther} {
		rec = restDo(t, restAs(router, who), http.MethodDelete, "/api/v1/workflows/user-wf?result=json", nil)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	}
	assert.DirExists(t, mine)
}

func TestWorkflowScope_ExactReadsReachShadowedSharedCopy(t *testing.T) {
	router, root := newCanonicalRouter(t)
	seedScopedWorkflow(t, root, workflow.Private(restUser.UserID), "dup", "private copy", map[string]string{"private-only.md": "p"})
	seedScopedWorkflow(t, root, workflow.Shared(), "dup", "shared copy", map[string]string{"shared-only.md": "shared text"})
	as := restAs(router, restUser)

	desc := func(target string) string {
		rec := restDo(t, as, http.MethodGet, target, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return restJSON[map[string]any](t, rec)["description"].(string)
	}
	assert.Equal(t, "private copy", desc("/api/v1/workflows/dup"), "no workflowScope: effective (private-first) read")
	assert.Equal(t, "shared copy", desc("/api/v1/workflows/dup?workflowScope=shared"))
	assert.Equal(t, "private copy", desc("/api/v1/workflows/dup?workflowScope=private"))

	rec := restDo(t, as, http.MethodGet, "/api/v1/workflows/dup/files?workflowScope=shared", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	files := restJSON[[]string](t, rec)
	assert.Contains(t, files, "shared-only.md")
	assert.NotContains(t, files, "private-only.md")

	rec = restDo(t, as, http.MethodGet, "/api/v1/workflows/dup/files/shared-only.md?result=json&workflowScope=shared", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.FileContent{Workflow: "dup", Path: "shared-only.md", Scope: "shared", Content: "shared text"}, restJSON[apidto.FileContent](t, rec))

	// The exact shared read never falls back to the private copy.
	rec = restDo(t, as, http.MethodGet, "/api/v1/workflows/dup/files/private-only.md?result=json&workflowScope=shared", nil)
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	assert.Equal(t, "file not found: private-only.md", libErr(t, rec).Error)
}

func TestWorkflowScope_OtherUsersPrivateIsNotFoundEvenForAdmin(t *testing.T) {
	router, root := newCanonicalRouter(t)
	seedScopedWorkflow(t, root, workflow.Private(restUser.UserID), "mine", "d", map[string]string{"a.md": "a"})

	for _, who := range []identity.Identity{restOther, restAdmin} {
		as := restAs(router, who)
		for _, target := range []string{
			"/api/v1/workflows/mine?workflowScope=private",
			"/api/v1/workflows/mine/files?workflowScope=private",
			"/api/v1/workflows/mine/files/a.md?result=json&workflowScope=private",
		} {
			rec := restDo(t, as, http.MethodGet, target, nil)
			assert.Equal(t, http.StatusNotFound, rec.Code, "%s as %s: %s", target, who.Role, rec.Body.String())
		}
	}

	rec := restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/mine/files/a.md?result=json&workflowScope=private", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"workflow":"mine","path":"a.md","scope":"private","content":"a"}`, rec.Body.String())
}

func TestWorkflowScope_RequestErrors(t *testing.T) {
	router, root := newCanonicalRouter(t)
	seedScopedWorkflow(t, root, workflow.Shared(), "dup", "shared copy", map[string]string{"a.md": "a"})
	as := restAs(router, restUser)

	cases := []struct{ target, want string }{
		{"/api/v1/workflows/dup?workflowScope=public", "invalid workflowScope: use private or shared"},
		{"/api/v1/workflows/dup/files?workflowScope=public", "invalid workflowScope: use private or shared"},
		{"/api/v1/workflows/dup/files/a.md?result=json&workflowScope=public", "invalid workflowScope: use private or shared"},
		{"/api/v1/workflows/dup/files/a.md?workflowScope=shared", "workflowScope requires result=json"},
		{"/api/v1/workflows/@lib/files?workflowScope=shared", "workflowScope is not valid with name @lib"},
		{"/api/v1/workflows/@lib/files/a.md?result=json&workflowScope=shared", "workflowScope is not valid with name @lib"},
		{"/api/v1/workflows/@lib?workflowScope=shared", "workflowScope is not valid with name @lib"},
		{"/api/v1/workflows/dup/files/@lib/x.md?result=json&workflowScope=shared", "invalid library path: @lib/x.md"},
	}
	for _, tc := range cases {
		rec := restDo(t, as, http.MethodGet, tc.target, nil)
		require.Equal(t, http.StatusBadRequest, rec.Code, "%s: %s", tc.target, rec.Body.String())
		assert.Equal(t, tc.want, libErr(t, rec).Error, tc.target)
	}
}

func TestWorkflowScope_WindowAppliesAfterExactList(t *testing.T) {
	router, root := newCanonicalRouter(t)
	seedScopedWorkflow(t, root, workflow.Shared(), "dup", "shared copy", map[string]string{"a.md": "a", "b.md": "b", "c.md": "c"})
	seedScopedWorkflow(t, root, workflow.Private(restUser.UserID), "dup", "private copy", nil)
	as := restAs(router, restUser)

	rec := restDo(t, as, http.MethodGet, "/api/v1/workflows/dup/files?workflowScope=shared", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	full := restJSON[[]string](t, rec)
	require.GreaterOrEqual(t, len(full), 3)

	rec = restDo(t, as, http.MethodGet, "/api/v1/workflows/dup/files?workflowScope=shared&limit=1&offset=1", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, full[1:2], restJSON[[]string](t, rec))
}

func TestCanonicalScheduleDelete_Roles(t *testing.T) {
	owner := testUser()
	other := testUser()
	admin := identity.Identity{UserID: uuid.New(), Username: "admin", Role: identity.RoleAdmin}

	t.Run("owner gets the JSON result", func(t *testing.T) {
		repo := newSchedTestRepo()
		s := seedSchedule(repo, owner.UserID)
		w := do(t, schedRouter(t, repo, true, owner), http.MethodDelete, "/schedules/"+s.ID.String()+"?result=json", "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, `{"status":"deleted","id":"`+s.ID.String()+`"}`, w.Body.String())
		assert.Empty(t, repo.m)
	})
	t.Run("admin may delete another user's schedule", func(t *testing.T) {
		repo := newSchedTestRepo()
		s := seedSchedule(repo, owner.UserID)
		w := do(t, schedRouter(t, repo, true, admin), http.MethodDelete, "/schedules/"+s.ID.String()+"?result=json", "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Empty(t, repo.m)
	})
	t.Run("another regular user is forbidden by the service", func(t *testing.T) {
		repo := newSchedTestRepo()
		s := seedSchedule(repo, owner.UserID)
		w := do(t, schedRouter(t, repo, true, other), http.MethodDelete, "/schedules/"+s.ID.String()+"?result=json", "")
		require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Len(t, repo.m, 1)
	})
	t.Run("unsupported result value deletes nothing", func(t *testing.T) {
		repo := newSchedTestRepo()
		s := seedSchedule(repo, owner.UserID)
		w := do(t, schedRouter(t, repo, true, owner), http.MethodDelete, "/schedules/"+s.ID.String()+"?result=text", "")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "unsupported result value: text")
		assert.Len(t, repo.m, 1)
	})
	t.Run("legacy delete stays 204 with no body", func(t *testing.T) {
		repo := newSchedTestRepo()
		s := seedSchedule(repo, owner.UserID)
		w := do(t, schedRouter(t, repo, true, owner), http.MethodDelete, "/schedules/"+s.ID.String(), "")
		require.Equal(t, http.StatusNoContent, w.Code)
		assert.Empty(t, w.Body.String())
		assert.Empty(t, repo.m)
	})
}
