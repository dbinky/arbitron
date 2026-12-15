package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A decoder that accepts only a prefix, or turns null into a zero Workflow,
// must fail these assertions at the real filesystem and revision sinks.
func TestWorkflowManifestRESTRefusalsPreserveStorage(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	router := apiRouterLocal(t, ds)
	ctx := adminCtxForLocalUser(t, ds)
	cases := []struct {
		name string
		body func(string) string
	}{
		{"empty", func(string) string { return "" }},
		{"whitespace", func(string) string { return " \n\t" }},
		{"null", func(string) string { return " \nnull\t" }},
		{"array", func(string) string { return "[]" }},
		{"string", func(string) string { return `"manifest"` }},
		{"number", func(string) string { return "42" }},
		{"boolean", func(string) string { return "true" }},
		{"malformed", func(string) string { return `{"name":` }},
		{"wrong field type", func(name string) string { return fmt.Sprintf(`{"name":%q,"nodes":42}`, name) }},
		{"trailing object", func(name string) string { return cliManifest(name, "rejected") + ` {"unexpected":true}` }},
		{"trailing null", func(name string) string { return cliManifest(name, "rejected") + " null" }},
		{"trailing garbage", func(name string) string { return cliManifest(name, "rejected") + " !" }},
		{"oversized object", func(name string) string { return cliManifest(name, strings.Repeat("x", 1<<20)) }},
		{"oversized suffix", func(name string) string { return cliManifest(name, "rejected") + strings.Repeat(" ", 1<<20) }},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name := fmt.Sprintf("refused-%d", i)
			manifestPath := filepath.Join(ds.cfg.Workspace.Path, "users", localDefaultUser.String(), name, "workflow.json")

			created := apiCall(t, router, http.MethodPost, "/api/v1/workflows", []byte(tc.body(name)))
			assert.Equal(t, http.StatusBadRequest, created.Code, created.Body.String())
			assert.Equal(t, "BAD_REQUEST", apiJSON[adapthttp.ErrorResponse](t, created).Code)
			assert.NoDirExists(t, filepath.Dir(manifestPath), "refused create must not write a workflow tree")
			assert.Equal(t, 0, registryRows(t, ds, name), "refused create must not claim the name")

			// Use a separate, stamped workflow so a faulty create cannot affect
			// the update fixture or make this test pass via an unrelated conflict.
			name += "-existing"
			beforeWF := saveWorkflowRead(t, ds, name)
			manifestPath = filepath.Join(ds.cfg.Workspace.Path, "users", localDefaultUser.String(), name, "workflow.json")
			before, err := os.ReadFile(manifestPath)
			require.NoError(t, err)
			updated := apiCall(t, router, http.MethodPut, "/api/v1/workflows/"+name, []byte(tc.body(name)))
			assert.Equal(t, http.StatusBadRequest, updated.Code, updated.Body.String())
			assert.Equal(t, "BAD_REQUEST", apiJSON[adapthttp.ErrorResponse](t, updated).Code)
			after, err := os.ReadFile(manifestPath)
			require.NoError(t, err)
			assert.True(t, bytes.Equal(before, after), "refused update changed stored manifest bytes")
			afterWF, err := ds.workflowSvc.Load(ctx, name)
			require.NoError(t, err)
			assert.Equal(t, beforeWF.SavedRevision(), afterWF.SavedRevision(), "refused update changed revision")
		})
	}
}

func TestWorkflowManifestRESTAcceptsBodyAtLimit(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	router := apiRouterLocal(t, ds)
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		body := cliManifest("at-limit", "bounded manifest")
		target := "/api/v1/workflows"
		wantStatus := http.StatusCreated
		if method == http.MethodPut {
			// The path remains authoritative even when the body names another workflow.
			body = cliManifest("different-name", "bounded update")
			target += "/at-limit"
			wantStatus = http.StatusOK
		}
		body += strings.Repeat(" ", (1<<20)-len(body))
		rec := apiCall(t, router, method, target, []byte(body))
		require.Equal(t, wantStatus, rec.Code, rec.Body.String())
		wf, err := ds.workflowSvc.Load(adminCtxForLocalUser(t, ds), "at-limit")
		require.NoError(t, err)
		assert.Equal(t, "at-limit", wf.Name)
		require.NotEmpty(t, wf.SavedRevision())
		require.Len(t, wf.Nodes, 1)
		assert.Equal(t, float64(1.5), wf.Nodes[0].Config.Operations[0].Value)
	}
}

type manifestBodyFailure struct{}

func (manifestBodyFailure) Read([]byte) (int, error) {
	return 0, errors.New("SYNTHETIC private body failure")
}

func TestWorkflowManifestRESTReadFailurePreservesStorage(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	router := apiRouterLocal(t, ds)
	beforeWF := saveWorkflowRead(t, ds, "read-failure")
	manifestPath := filepath.Join(ds.cfg.Workspace.Path, "users", localDefaultUser.String(), "read-failure", "workflow.json")
	before, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		name, target := "failed-create", "/api/v1/workflows"
		if method == http.MethodPut {
			name, target = "read-failure", target+"/read-failure"
		}
		// A complete valid prefix followed by an I/O failure used to be accepted.
		req := httptest.NewRequest(method, target, io.MultiReader(strings.NewReader(cliManifest(name, "rejected")), manifestBodyFailure{}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		assert.Equal(t, "BAD_REQUEST", apiJSON[adapthttp.ErrorResponse](t, rec).Code)
		assert.NotContains(t, rec.Body.String(), "SYNTHETIC")
		after, err := os.ReadFile(manifestPath)
		require.NoError(t, err)
		assert.True(t, bytes.Equal(before, after), "failed read changed stored manifest")
		afterWF, err := ds.workflowSvc.Load(adminCtxForLocalUser(t, ds), "read-failure")
		require.NoError(t, err)
		assert.Equal(t, beforeWF.SavedRevision(), afterWF.SavedRevision())
		assert.NoDirExists(t, filepath.Join(ds.cfg.Workspace.Path, "users", localDefaultUser.String(), "failed-create"))
		assert.Equal(t, 0, registryRows(t, ds, "failed-create"))
	}
}

func TestWorkflowManifestMCPNullRefusalPreservesStorage(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	srv := newMCPServer(ds)
	ctx := adminCtxForLocalUser(t, ds)
	beforeWF := saveWorkflowRead(t, ds, "mcp-existing")
	manifestPath := filepath.Join(ds.cfg.Workspace.Path, "users", localDefaultUser.String(), "mcp-existing", "workflow.json")
	before, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	for _, tool := range []string{"workflow_create", "workflow_update"} {
		t.Run(tool, func(t *testing.T) {
			res := callMCPTool(t, srv, ctx, tool, map[string]any{"name": "mcp-existing", "manifest": " \nnull\t"})
			assert.True(t, res.IsError, mcpText(t, res))
			if res.IsError {
				requireMCPCodedError(t, res, "BAD_REQUEST", "manifest must be a JSON object")
			}
			after, err := os.ReadFile(manifestPath)
			require.NoError(t, err)
			assert.Equal(t, before, after)
			afterWF, err := ds.workflowSvc.LoadExact(ctx, workflow.Private(localDefaultUser), "mcp-existing")
			require.NoError(t, err)
			assert.Equal(t, beforeWF.SavedRevision(), afterWF.SavedRevision())
		})
	}
}
