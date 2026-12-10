package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/arbitron/arbitron/adapter/arbcli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/workflow"
)

// checkRefsFinding is one NDJSON line of `arb workflow check-refs`.
type checkRefsFinding struct {
	Kind       string `json:"kind"`
	Workflow   string `json:"workflow"`
	Scope      string `json:"scope"`
	File       string `json:"file"`
	Line       int    `json:"line"`
	Tool       string `json:"tool"`
	Token      string `json:"token"`
	Confidence string `json:"confidence"`
}

func parseCheckRefsFindings(t *testing.T, stdout string) []checkRefsFinding {
	t.Helper()
	var out []checkRefsFinding
	for _, line := range strings.Split(stdout, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		var f checkRefsFinding
		require.NoError(t, dec.Decode(&f), "check-refs stdout line is not a finding: %q", line)
		require.ErrorIs(t, dec.Decode(new(any)), io.EOF, "finding line must contain exactly one JSON value")
		out = append(out, f)
	}
	return out
}

type sampleScanReport struct {
	Complete  bool `json:"complete"`
	Workflows []struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
		Files int    `json:"files"`
	} `json:"workflows"`
	Library struct {
		Private int `json:"private"`
		Shared  int `json:"shared"`
	} `json:"library"`
	FilesScanned  int `json:"filesScanned"`
	Findings      int `json:"findings"`
	Dispositioned int `json:"dispositioned"`
}

// requireCheckRefsReport parses the scanner's actual scope evidence. A read
// failure, duplicate/malformed report or empty scan cannot pass as clean.
func requireCheckRefsReport(t *testing.T, stderr string) sampleScanReport {
	t.Helper()
	var found []sampleScanReport
	for _, line := range strings.Split(stderr, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var env struct {
			CheckRefs *sampleScanReport `json:"checkRefs"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &env), "stderr metadata must be JSON")
		if env.CheckRefs != nil {
			found = append(found, *env.CheckRefs)
		}
	}
	require.Len(t, found, 1, "exactly one completed scope report is required")
	require.True(t, found[0].Complete)
	require.Greater(t, found[0].FilesScanned, 0, "fixture scan must not be empty")
	return found[0]
}

func libPathEscape(rel string) string {
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// putLibFile writes an @lib file through the real REST route (raw body).
func putLibFile(t *testing.T, baseURL, rel, scope string, content []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, baseURL+"/api/v1/workflows/@lib/files/"+libPathEscape(rel)+"?scope="+scope, bytes.NewReader(content))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.True(t, resp.StatusCode >= 200 && resp.StatusCode < 300, "PUT @lib/%s (%s): %d %s", rel, scope, resp.StatusCode, body)
}

func TestCheckRefsFixture_FindsRemovedToolsInBothLibScopes(t *testing.T) {
	ds, _ := bootShapeStack(t)
	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	t.Cleanup(srv.Close)

	removed := apiparity.RemovedTools()
	var bare, prefixed strings.Builder
	for _, name := range removed {
		bare.WriteString("Call `" + name + "` to follow the run.\n")
		prefixed.WriteString("allowed tool: mcp__arbitron__" + name + "\n")
	}
	require.Len(t, removed, 4)
	// Identical paths force exact reads: an effective read would hide the shared
	// content behind the caller's private copy.
	putLibFile(t, srv.URL, "probe/stale.md", "private", []byte(bare.String()))
	putLibFile(t, srv.URL, "probe/stale.md", "shared", []byte(prefixed.String()))
	shadowWorkflowRead(t, ds)
	ctx := adminCtxForLocalUser(t, ds)
	require.NoError(t, ds.workflowRepo.WriteFile(ctx, workflow.Private(localDefaultUser), "dup", "private.md", []byte(bare.String())))
	require.NoError(t, ds.workflowRepo.WriteFile(ctx, workflow.Shared(), "dup", "shared.md", []byte(prefixed.String())))

	stdout, stderr, code := runArb(t, srv.URL, "", map[string]string{}, "workflow", "check-refs")
	require.Equal(t, arbcli.ExitRejected, code, "stderr: %s", stderr)

	found := map[string]bool{}
	for _, f := range parseCheckRefsFindings(t, stdout) {
		if f.Kind == "removed_tool" {
			found[f.Workflow+"|"+f.Scope+"|"+f.File+"|"+f.Tool] = true
		}
	}
	for _, name := range removed {
		for _, identity := range []string{"@lib|private|probe/stale.md", "@lib|shared|probe/stale.md", "dup|private|private.md", "dup|shared|shared.md"} {
			require.True(t, found[identity+"|"+name], "%s: %s missing; findings: %s", identity, name, stdout)
		}
	}
	report := requireCheckRefsReport(t, stderr)
	require.Len(t, report.Workflows, 2)
	for i, scope := range []string{"private", "shared"} {
		require.Equal(t, "dup", report.Workflows[i].Name)
		require.Equal(t, scope, report.Workflows[i].Scope)
		require.Equal(t, 2, report.Workflows[i].Files)
	}
	require.Equal(t, 1, report.Library.Private)
	require.Equal(t, 1, report.Library.Shared)
	require.Equal(t, 6, report.FilesScanned)
	require.Equal(t, len(parseCheckRefsFindings(t, stdout)), report.Findings)

	// All other requests still traverse the real router. No error control may
	// produce findings or a completed (potentially misleading) clean report.
	router := adapthttp.NewRouterFromDeps(ds.httpDeps())
	for _, tc := range []struct {
		name, path, query, value, body string
		status, exit                   int
	}{
		{"workflow read", "/api/v1/workflows/dup/files/workflow.json", "workflowScope", "shared", `{"error":"synthetic failure","code":"INTERNAL_ERROR"}`, http.StatusInternalServerError, arbcli.ExitUnavailable},
		{"shadowed library read", "/api/v1/workflows/@lib/files/probe/stale.md", "scope", "shared", `{"error":"forbidden","code":"FORBIDDEN"}`, http.StatusForbidden, arbcli.ExitAuth},
		{"malformed scan list", "/api/v1/workflows", "", "", `{}`, http.StatusOK, arbcli.ExitError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tc.path && (tc.query == "" || r.URL.Query().Get(tc.query) == tc.value) {
					hits.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
					return
				}
				router.ServeHTTP(w, r)
			}))
			t.Cleanup(broken.Close)
			out, errOut, exit := runArb(t, broken.URL, "", nil, "workflow", "check-refs")
			require.Equal(t, tc.exit, exit, errOut)
			require.Equal(t, int32(1), hits.Load())
			require.Empty(t, out)
			require.NotContains(t, errOut, `"checkRefs"`)
		})
	}
}
