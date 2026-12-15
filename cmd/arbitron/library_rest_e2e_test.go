package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/audit"
)

// The local operator (admin) writes the shared library over REST; the bytes
// land on disk and another user's REST and MCP effective reads see them.
func TestRESTLibE2E_SharedWriteReachesDiskAndMCP(t *testing.T) {
	ds, workspaceDir := bootGroupAuthoringStack(t)
	router := apiRouterLocal(t, ds)

	rec := apiCall(t, router, http.MethodPut, "/api/v1/workflows/@lib/files/common.md?scope=shared", []byte("shared text"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"written"}`, rec.Body.String())
	got, err := os.ReadFile(filepath.Join(workspaceDir, "shared", "_lib", "common.md"))
	require.NoError(t, err)
	assert.Equal(t, "shared text", string(got))

	// The HTTP branch must use the wired service, including its audit sink.
	adminCtx := adminCtxForLocalUser(t, ds)
	events, err := ds.auditSvc.ListByTarget(adminCtx, "@lib")
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, audit.ActionLibEditShared, events[0].Action)
	assert.JSONEq(t, `{"path":"common.md","op":"write"}`, events[0].Detail)

	regular := apiRouterAs(t, ds, apiRegular(apiRegularUser))
	rec = apiCall(t, regular, http.MethodGet, "/api/v1/workflows/@lib/files/common.md", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "application/octet-stream", rec.Header().Get("Content-Type"))
	assert.Equal(t, "shared text", rec.Body.String())

	rec = apiCall(t, regular, http.MethodGet, "/api/v1/workflows/@lib/files", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.LibraryListing{Private: []string{}, Shared: []string{"common.md"}}, apiJSON[apidto.LibraryListing](t, rec))

	srv := newGroupMCPServer(ds)
	res := callMCPTool(t, srv, libUserCtx(apiRegular(apiRegularUser)), "workflow_read_file",
		map[string]any{"name": "@lib", "path": "common.md"})
	require.False(t, res.IsError, mcpText(t, res))
	assert.Equal(t, "shared text", mcpFileContent(t, res).Content)
}

func TestRESTLibE2E_RegularUserPrivateRoundTrip(t *testing.T) {
	ds, workspaceDir := bootGroupAuthoringStack(t)
	regular := apiRouterAs(t, ds, apiRegular(apiRegularUser))
	onDisk := filepath.Join(workspaceDir, "users", apiRegularUser.String(), "_lib", "mine.md")

	rec := apiCall(t, regular, http.MethodPut, "/api/v1/workflows/@lib/files/mine.md", []byte("mine"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got, err := os.ReadFile(onDisk)
	require.NoError(t, err)
	assert.Equal(t, "mine", string(got))

	rec = apiCall(t, regular, http.MethodGet, "/api/v1/workflows/@lib/files", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"mine.md"}, apiJSON[apidto.LibraryListing](t, rec).Private)

	rec = apiCall(t, regular, http.MethodDelete, "/api/v1/workflows/@lib/files/mine.md", nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Empty(t, rec.Body.String())
	assert.NoFileExists(t, onDisk)
}

func TestRESTLibE2E_RegularUserSharedWriteForbidden(t *testing.T) {
	ds, workspaceDir := bootGroupAuthoringStack(t)
	regular := apiRouterAs(t, ds, apiRegular(apiRegularUser))

	rec := apiCall(t, regular, http.MethodPut, "/api/v1/workflows/@lib/files/evil.md?scope=shared", []byte("x"))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	restErr := apiJSON[adapthttp.ErrorResponse](t, rec)
	assert.Equal(t, "FORBIDDEN", restErr.Code)
	assert.Equal(t, "the shared library requires admin", restErr.Error)
	assert.NoFileExists(t, filepath.Join(workspaceDir, "shared", "_lib", "evil.md"))

	srv := newGroupMCPServer(ds)
	res := callMCPTool(t, srv, libUserCtx(apiRegular(apiRegularUser)), "workflow_write_file",
		map[string]any{"name": "@lib", "path": "evil.md", "content": "x", "scope": "shared"})
	require.True(t, res.IsError)
	requireMCPCodedError(t, res, restErr.Code, restErr.Error, "both transports print the same refusal")
}

func TestRESTLibE2E_RefusalTextsMatchMCP(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	regular := apiRouterAs(t, ds, apiRegular(apiRegularUser))
	srv := newGroupMCPServer(ds)
	mcpCtx := libUserCtx(apiRegular(apiRegularUser))

	cases := []struct {
		name       string
		restTarget string
		wantStatus int
		tool       string
		args       map[string]any
	}{
		{"reserved spelling", "/api/v1/workflows/@LIB/files", http.StatusNotFound,
			"workflow_list_files", map[string]any{"name": "@LIB"}},
		{"scope on ordinary workflow", "/api/v1/workflows/group-child/files?scope=private", http.StatusBadRequest,
			"workflow_list_files", map[string]any{"name": "group-child", "scope": "private"}},
		{"unknown scope", "/api/v1/workflows/@lib/files/x.md?scope=public", http.StatusBadRequest,
			"workflow_read_file", map[string]any{"name": "@lib", "path": "x.md", "scope": "public"}},
		{"missing library file", "/api/v1/workflows/@lib/files/missing.md", http.StatusNotFound,
			"workflow_read_file", map[string]any{"name": "@lib", "path": "missing.md"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := apiCall(t, regular, http.MethodGet, tc.restTarget, nil)
			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
			restErr := apiJSON[adapthttp.ErrorResponse](t, rec)

			res := callMCPTool(t, srv, mcpCtx, tc.tool, tc.args)
			require.True(t, res.IsError)
			if tc.name == "reserved spelling" {
				assert.Equal(t, "workflow not found: @LIB", restErr.Error, "legacy REST refusal is unchanged")
				requireMCPCodedError(t, res, restErr.Code, `"@LIB" is reserved; use @lib`, "MCP retains its caller-facing refusal with REST's code")
			} else {
				requireMCPCodedError(t, res, restErr.Code, restErr.Error, tc.name)
			}
		})
	}
}
