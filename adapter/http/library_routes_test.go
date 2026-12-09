package http_test

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/filesystem"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// newLibraryRESTRouter builds the production router over a real filesystem
// workflow repo and (optionally) a real library store in a temp workspace.
func newLibraryRESTRouter(t *testing.T, withStore bool) (http.Handler, string) {
	t.Helper()
	root := t.TempDir()
	repo := filesystem.NewWorkflowRepo(root)
	svc := workflow.NewWorkflowService(repo, nil)
	svc.SetScopedFileReader(filesystem.NewFileReader(root))
	if withStore {
		svc.SetLibraryStore(filesystem.NewLibraryStore(root))
	}
	router := adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{
		Config:      &config.Config{},
		Workflows:   repo,
		WorkflowSvc: svc,
		FileReader:  filesystem.NewFileReader(root),
	})
	return router, root
}

func libFilePath(root string, scope workflow.Scope, rel string) string {
	if scope.Kind == workflow.ScopeShared {
		return filepath.Join(root, "shared", "_lib", filepath.FromSlash(rel))
	}
	return filepath.Join(root, "users", scope.OwnerID.String(), "_lib", filepath.FromSlash(rel))
}

func seedLibFile(t *testing.T, root string, scope workflow.Scope, rel, content string) {
	t.Helper()
	full := libFilePath(root, scope, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
}

func libErr(t *testing.T, rec *httptest.ResponseRecorder) adapthttp.ErrorResponse {
	t.Helper()
	return restJSON[adapthttp.ErrorResponse](t, rec)
}

// assertNoFilesUnder fails if any regular file exists under root (lock files
// excluded): refused requests must not touch the workspace.
func assertNoFilesUnder(t *testing.T, root string) {
	t.Helper()
	var created []string
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.Contains(p, ".arbitron-locks") {
			created = append(created, p)
		}
		return err
	}))
	assert.Empty(t, created, "a refused request must not create files")
}

const libPlainManifest = `{"name":"plain","description":"d","inputs":[],"nodes":[{"id":"n1","type":"transform","entrypoint":true,"config":{}}],"edges":[]}`

func TestRESTLib_ListReturnsBothScopes(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	seedLibFile(t, root, workflow.Private(restUser.UserID), "mine.md", "m")
	seedLibFile(t, root, workflow.Private(restOther.UserID), "theirs.md", "t")
	seedLibFile(t, root, workflow.Shared(), "common.md", "c")

	rec := restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/@lib/files", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.LibraryListing{Private: []string{"mine.md"}, Shared: []string{"common.md"}},
		restJSON[apidto.LibraryListing](t, rec))

	// scope is validated but does not narrow the listing (MCP rule).
	rec = restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/@lib/files?scope=shared", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"mine.md"}, restJSON[apidto.LibraryListing](t, rec).Private)

	// An admin sees its own (empty) private library, never another user's.
	rec = restDo(t, restAs(router, restAdmin), http.MethodGet, "/api/v1/workflows/@lib/files", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"private":[],"shared":["common.md"]}`, rec.Body.String())
}

func TestRESTLib_ListEmptyIsNeverNull(t *testing.T) {
	router, _ := newLibraryRESTRouter(t, true)
	rec := restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/@lib/files", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"private":[],"shared":[]}`, rec.Body.String())
}

func TestRESTLib_ListHonorsExplicitWindow(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	for _, name := range []string{"a.md", "b.md", "c.md"} {
		seedLibFile(t, root, workflow.Private(restUser.UserID), name, "private")
		seedLibFile(t, root, workflow.Shared(), name, "shared")
	}
	rec := restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/@lib/files?limit=1&offset=1", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"private":["b.md"],"shared":["b.md"]}`, rec.Body.String())
	rec = restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/@lib/files?offset=99", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"private":[],"shared":[]}`, rec.Body.String())
	for _, q := range []string{"?limit=0", "?offset=-1"} {
		rec = restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/@lib/files"+q, nil)
		require.Equal(t, http.StatusBadRequest, rec.Code, q)
		assert.Equal(t, "BAD_REQUEST", libErr(t, rec).Code, q)
	}
}

func TestRESTLib_ReadPrivateThenShared(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	seedLibFile(t, root, workflow.Private(restUser.UserID), "common.md", "private copy")
	seedLibFile(t, root, workflow.Shared(), "common.md", "shared copy")
	seedLibFile(t, root, workflow.Shared(), "only-shared.md", "shared only")

	cases := []struct {
		name   string
		who    identity.Identity
		target string
		want   string
	}{
		{"default prefers the caller's private copy", restUser, "/api/v1/workflows/@lib/files/common.md", "private copy"},
		{"explicit shared is exact", restUser, "/api/v1/workflows/@lib/files/common.md?scope=shared", "shared copy"},
		{"explicit private is exact", restUser, "/api/v1/workflows/@lib/files/common.md?scope=private", "private copy"},
		{"default falls through to shared", restOther, "/api/v1/workflows/@lib/files/common.md", "shared copy"},
		{"admin default without a private copy", restAdmin, "/api/v1/workflows/@lib/files/only-shared.md", "shared only"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := restDo(t, restAs(router, tc.who), http.MethodGet, tc.target, nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, "application/octet-stream", rec.Header().Get("Content-Type"))
			assert.Equal(t, tc.want, rec.Body.String())
		})
	}

	// An explicit private read never falls back to shared.
	rec := restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/@lib/files/only-shared.md?scope=private", nil)
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	e := libErr(t, rec)
	assert.Equal(t, "NOT_FOUND", e.Code)
	assert.Equal(t, "not found: only-shared.md", e.Error)
}

func TestRESTLib_WriteDefaultsToCallersPrivateLibrary(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	rec := restDo(t, restAs(router, restUser), http.MethodPut, "/api/v1/workflows/@lib/files/notes/a.md", []byte("hello"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"written"}`, rec.Body.String())

	got, err := os.ReadFile(libFilePath(root, workflow.Private(restUser.UserID), "notes/a.md"))
	require.NoError(t, err)
	assert.Equal(t, "hello", string(got))
	assert.NoFileExists(t, libFilePath(root, workflow.Shared(), "notes/a.md"))
}

func TestRESTLib_SharedWriteRequiresAdmin(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	// The handler forwards the scope; workflow.Service.libraryMutate refuses.
	for _, who := range []identity.Identity{restUser, restOther} {
		rec := restDo(t, restAs(router, who), http.MethodPut, "/api/v1/workflows/@lib/files/x.md?scope=shared", []byte("nope"))
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		e := libErr(t, rec)
		assert.Equal(t, "FORBIDDEN", e.Code)
		assert.Equal(t, "the shared library requires admin", e.Error)
	}
	assert.NoFileExists(t, libFilePath(root, workflow.Shared(), "x.md"), "a refused write changes nothing")

	rec := restDo(t, restAs(router, restAdmin), http.MethodPut, "/api/v1/workflows/@lib/files/x.md?scope=shared", []byte("shared"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got, err := os.ReadFile(libFilePath(root, workflow.Shared(), "x.md"))
	require.NoError(t, err)
	assert.Equal(t, "shared", string(got))
}

func TestRESTLib_DeleteFile(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	seedLibFile(t, root, workflow.Private(restUser.UserID), "gone.md", "g")
	seedLibFile(t, root, workflow.Shared(), "keep.md", "k")

	rec := restDo(t, restAs(router, restUser), http.MethodDelete, "/api/v1/workflows/@lib/files/gone.md", nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Empty(t, rec.Body.String())
	assert.NoFileExists(t, libFilePath(root, workflow.Private(restUser.UserID), "gone.md"))

	rec = restDo(t, restAs(router, restUser), http.MethodDelete, "/api/v1/workflows/@lib/files/keep.md?scope=shared", nil)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.FileExists(t, libFilePath(root, workflow.Shared(), "keep.md"))

	rec = restDo(t, restAs(router, restAdmin), http.MethodDelete, "/api/v1/workflows/@lib/files/keep.md?scope=shared", nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.NoFileExists(t, libFilePath(root, workflow.Shared(), "keep.md"))

	rec = restDo(t, restAs(router, restUser), http.MethodDelete, "/api/v1/workflows/@lib/files/missing.md", nil)
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	assert.Equal(t, "not found: missing.md", libErr(t, rec).Error)
}

type libCall struct {
	method, target string
	body           []byte
}

func libCallsFor(name, query string) []libCall {
	base := "/api/v1/workflows/" + name + "/files"
	return []libCall{
		{http.MethodGet, base + query, nil},
		{http.MethodGet, base + "/x.md" + query, nil},
		{http.MethodPut, base + "/x.md" + query, []byte("x")},
		{http.MethodDelete, base + "/x.md" + query, nil},
	}
}

func TestRESTLib_ReservedSpellingsRejected(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	for _, name := range []string{"@LIB", "@Lib", "_lib", "_LIB"} {
		for _, c := range libCallsFor(name, "") {
			rec := restDo(t, restAs(router, restAdmin), c.method, c.target, c.body)
			require.Equal(t, http.StatusNotFound, rec.Code, "%s %s", c.method, c.target)
			e := libErr(t, rec)
			assert.Equal(t, "NOT_FOUND", e.Code)
			assert.Equal(t, "workflow not found: "+name, e.Error)
		}
	}
	assertNoFilesUnder(t, root)
}

func TestRESTLib_ScopeOnOrdinaryWorkflowRejected(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	for _, scope := range []string{"private", "shared", "bogus"} {
		for _, c := range libCallsFor("my-wf", "?scope="+scope) {
			rec := restDo(t, restAs(router, restAdmin), c.method, c.target, c.body)
			require.Equal(t, http.StatusBadRequest, rec.Code, "%s %s", c.method, c.target)
			assert.Equal(t, "scope is only valid with name @lib", libErr(t, rec).Error)
		}
	}
	assertNoFilesUnder(t, root)
}

func TestRESTLib_UnknownScopeRejected(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	for _, scope := range []string{"public", "Shared", "PRIVATE"} {
		for _, c := range libCallsFor("@lib", "?scope="+scope) {
			rec := restDo(t, restAs(router, restAdmin), c.method, c.target, c.body)
			require.Equal(t, http.StatusBadRequest, rec.Code, "%s %s", c.method, c.target)
			assert.Equal(t, fmt.Sprintf("invalid scope %q: use \"private\" or \"shared\"", scope), libErr(t, rec).Error)
		}
	}
	assertNoFilesUnder(t, root)
}

func TestRESTLib_EscapedNameRoutesToLibrary(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	seedLibFile(t, root, workflow.Private(restUser.UserID), "a-b.md", "escaped ok")

	rec := restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/%40lib/files/a%2Db.md", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "escaped ok", rec.Body.String())
}

func TestRESTLib_InvalidLibraryPathRejected(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		rec := restDo(t, restAs(router, restUser), method, "/api/v1/workflows/@lib/files/workflow.json", []byte("{}"))
		require.Equal(t, http.StatusBadRequest, rec.Code, "%s: %s", method, rec.Body.String())
		assert.Equal(t, "invalid library path: workflow.json", libErr(t, rec).Error, method)
	}
	rec := restDo(t, restAs(router, restUser), http.MethodPut, "/api/v1/workflows/@lib/files/", []byte("x"))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Equal(t, "file path is required", libErr(t, rec).Error)
	assertNoFilesUnder(t, root)
}

func TestRESTLib_LibraryUnavailableIs503(t *testing.T) {
	router, _ := newLibraryRESTRouter(t, false)
	rec := restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/@lib/files", nil)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.Equal(t, "UNAVAILABLE", libErr(t, rec).Code)
}

func TestRESTLib_NoIdentityIsUnauthenticated(t *testing.T) {
	router, _ := newLibraryRESTRouter(t, true)
	rec := restDo(t, router, http.MethodGet, "/api/v1/workflows/@lib/files", nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	assert.Equal(t, "UNAUTHENTICATED", libErr(t, rec).Code)
}

func TestRESTLib_OrdinaryWorkflowFilesUnchanged(t *testing.T) {
	router, root := newLibraryRESTRouter(t, true)
	dir := filepath.Join(root, "users", restUser.UserID.String(), "plain")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "workflow.json"), []byte(libPlainManifest), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "prompt.md"), []byte("hello"), 0o644))

	rec := restDo(t, restAs(router, restUser), http.MethodGet, "/api/v1/workflows/plain/files/prompt.md", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "application/octet-stream", rec.Header().Get("Content-Type"))
	assert.Equal(t, "hello", rec.Body.String())

	rec = restDo(t, restAs(router, restUser), http.MethodPut, "/api/v1/workflows/plain/files/notes.md", []byte("n"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"written"}`, rec.Body.String())
	assert.FileExists(t, filepath.Join(dir, "notes.md"))

	rec = restDo(t, restAs(router, restUser), http.MethodDelete, "/api/v1/workflows/plain/files/notes.md", nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Empty(t, rec.Body.String())
	assert.NoFileExists(t, filepath.Join(dir, "notes.md"))
}
