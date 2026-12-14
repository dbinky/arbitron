package arbcli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/stretchr/testify/require"
)

func TestCheckRefsSecretHarnessPrefixIsNeverPrinted(t *testing.T) {
	crWithRules(t, []string{"instance_subscribe"}, apiparity.CompatRule{Tool: "instance_get", Kind: "changed_envelope", Path: "$"})
	srv := newCRServer(t, crFixture{Workflows: []crWF{{Name: "secret-safe", Scope: "private", Files: map[string]string{
		manifestFileName: crManifest("secret-safe"), "prompt.md": "mcp__SYNTHETIC_PW__instance_subscribe mcp__SYNTHETIC_PW__instance_get",
	}}}})
	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")
	require.Equal(t, ExitRejected, res.Code, res.Stderr)
	require.NotContains(t, res.Stdout+res.Stderr, "SYNTHETIC_PW")
	require.Equal(t, crLine("changed_response", "secret-safe", "private", "prompt.md", 1, "instance_get", "instance_get", "candidate")+"\n"+crLine("removed_tool", "secret-safe", "private", "prompt.md", 1, "instance_subscribe", "instance_subscribe", "confirmed")+"\n", res.Stdout)
	candidate := refFinding{Kind: findingChangedResponse, Workflow: "secret-safe", Scope: "private", File: "prompt.md", Line: 1, Tool: "instance_get", Token: "instance_get", Confidence: confidenceCandidate}
	keys, err := loadDispositions(&RunContext{Env: &Env{Stdin: strings.NewReader(`{"dispositions":[{"kind":"changed_response","workflow":"secret-safe","scope":"private","file":"prompt.md","tool":"instance_get","token":"instance_get","reason":"reviewed"}]}`)}}, "-")
	require.NoError(t, err)
	kept, retired := applyDispositions([]refFinding{candidate}, keys)
	require.Empty(t, kept)
	require.Equal(t, 1, retired)
	// Drive the same canonical key through the actual file/stdin input and
	// command sink; a disposition must not match the secret-bearing prefix.
	res = p4Run(t, srv.URL, p4Opts{Stdin: `{"dispositions":[{"kind":"changed_response","workflow":"secret-safe","scope":"private","file":"prompt.md","tool":"instance_get","token":"instance_get","reason":"reviewed"}]}`}, "workflow", "check-refs", "--dispositions", "-")
	require.Equal(t, ExitRejected, res.Code, res.Stderr)
	require.Equal(t, crLine("removed_tool", "secret-safe", "private", "prompt.md", 1, "instance_subscribe", "instance_subscribe", "confirmed")+"\n", res.Stdout)
	require.NotContains(t, res.Stdout+res.Stderr, "SYNTHETIC_PW")
	require.Equal(t, 1, crDispMetaFrom(t, res.Stderr).CheckRefs.Dispositioned)
	for _, req := range srv.requests() {
		require.Equal(t, http.MethodGet, req.Method)
	}
}

func TestCheckRefs_EmptyScopesAndEmptyContentAreComplete(t *testing.T) {
	crWithRules(t, apiparity.RemovedTools())
	for _, workflows := range [][]crWF{nil, {{Name: "empty", Scope: "private", Files: map[string]string{manifestFileName: crManifest("empty"), "empty.md": ""}}}} {
		srv := newCRServer(t, crFixture{Workflows: workflows})
		res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")
		require.Equal(t, ExitOK, res.Code, res.Stderr)
		require.Empty(t, res.Stdout)
		meta := crMetaFrom(t, res.Stderr)
		require.NotNil(t, meta)
		require.True(t, meta.CheckRefs.Complete)
		require.Len(t, meta.CheckRefs.Workflows, len(workflows))
		require.Zero(t, meta.CheckRefs.Library.Private)
		require.Zero(t, meta.CheckRefs.Library.Shared)
		require.Equal(t, 2*len(workflows), meta.CheckRefs.FilesScanned)
		for _, req := range srv.requests() {
			require.Equal(t, http.MethodGet, req.Method)
		}
	}
}

func TestCheckRefs_AdditionalMalformedSuccessIsNeverClean(t *testing.T) {
	for _, tc := range []struct{ path, body string }{
		{"/api/v1/workflows", `{}`}, {"/api/v1/workflows", `[null]`},
		{"/api/v1/workflows/wf-a", `null`}, {"/api/v1/workflows/wf-a", `{"name":"wrong"}`},
		{"/api/v1/workflows/wf-a/files", `{}`},
		{"/api/v1/workflows/@lib/files", `null`}, {"/api/v1/workflows/@lib/files", `{"private":[],"shared":null}`},
		{"/api/v1/workflows/wf-a/files/workflow.json", `null`},
		{"/api/v1/workflows/wf-a/files/workflow.json", `{"workflow":"wf-a","path":"workflow.json","scope":"private","content":null}`},
		{"/api/v1/workflows/wf-a/files/workflow.json", `{"workflow":"wf-a","path":"wrong","scope":"private","content":""}`},
		{"/api/v1/workflows/wf-a/files/workflow.json", `{"workflow":"wf-a","path":"workflow.json","scope":"shared","content":""}`},
	} {
		t.Run(tc.path+tc.body, func(t *testing.T) {
			crWithRules(t, apiparity.RemovedTools())
			fx := crFindingsFixture()
			fx.Reply = func(r *http.Request) (string, bool) { return tc.body, r.URL.Path == tc.path }
			srv := newCRServer(t, fx)
			res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")
			require.Equal(t, ExitError, res.Code, res.Stderr)
			require.Empty(t, res.Stdout)
			require.Nil(t, crMetaFrom(t, res.Stderr))
			for _, req := range srv.requests() {
				require.Equal(t, http.MethodGet, req.Method)
			}
		})
	}
}

func TestDispositions_RequireExactlyOneObjectWithRealArray(t *testing.T) {
	for _, body := range []string{`null`, `{}`, `[]`, `{"dispositions":null}`, `{"dispositions":{}}`, `{"dispositions":[]} {}`, `{"dispositions":[]} trailing`, `{"dispositions":[null]}`} {
		t.Run(body, func(t *testing.T) {
			_, err := loadDispositions(&RunContext{Env: &Env{Stdin: strings.NewReader(body)}}, "-")
			require.Error(t, err)
		})
	}
	keys, err := loadDispositions(&RunContext{Env: &Env{Stdin: strings.NewReader(`{"dispositions":[]}`)}}, "-")
	require.NoError(t, err)
	require.Empty(t, keys)
}

// check-refs must never be able to write: the structural guard refuses any
// parity binding that is not GET, independent of what a fixture observes.
func TestCheckRefsBindingsAreReadOnly(t *testing.T) {
	want := map[string]string{
		"workflow_list": "/workflows", "workflow_get": "/workflows/{name}",
		"workflow_list_files": "/workflows/{name}/files", "workflow_read_file": "/workflows/{name}/files/*",
	}
	for tool, path := range want {
		b, err := readOnlyBinding(tool)
		require.NoError(t, err, tool)
		require.Equal(t, http.MethodGet, b.Method, tool)
		require.Equal(t, path, b.Path, tool)
	}
	for _, tool := range []string{"workflow_delete", "workflow_write_file", "workflow_create"} {
		_, err := readOnlyBinding(tool)
		var ce *CLIError
		require.ErrorAs(t, err, &ce, tool)
		require.Equal(t, ExitError, ce.Exit, tool)
		require.Contains(t, ce.Message, "read-only", tool)
	}
}
