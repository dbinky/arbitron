package arbcli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apiparity"
)

type crWF struct {
	Name, Scope string
	Files       map[string]string // relative path → content; "workflow.json" is the manifest
}

// crFixture is the fake server's content. The workflow file list never
// includes workflow.json, proving the manifest is read explicitly.
type crFixture struct {
	Workflows    []crWF
	Lib          map[string]map[string]string // "private"|"shared" → rel → content
	IgnoreOffset bool
	IgnoreLimit  bool
	Fail         func(r *http.Request) int            // non-zero: answer that status
	Reply        func(r *http.Request) (string, bool) // true: injected HTTP-200 body
}

func crCodeFor(status int) string {
	switch status {
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusForbidden:
		return "FORBIDDEN"
	case http.StatusServiceUnavailable:
		return "UNAVAILABLE"
	}
	return "INTERNAL_ERROR"
}

func crKeys(m map[string]string, skip string) []string {
	out := []string{}
	for k := range m {
		if k != skip {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func newCRServer(t *testing.T, fx crFixture) *p4Server {
	t.Helper()
	srv := newP4Server(t)
	failed := func(w http.ResponseWriter, r *http.Request) bool {
		if fx.Reply != nil {
			if body, ok := fx.Reply(r); ok {
				p4JSON(w, http.StatusOK, body)
				return true
			}
		}
		if fx.Fail == nil {
			return false
		}
		if st := fx.Fail(r); st != 0 {
			p4JSON(w, st, fmt.Sprintf(`{"error":"injected %d","code":%q}`, st, crCodeFor(st)))
			return true
		}
		return false
	}
	find := func(name, scope string) (crWF, bool) {
		for _, wf := range fx.Workflows {
			if wf.Name == name && wf.Scope == scope {
				return wf, true
			}
		}
		return crWF{}, false
	}
	notFound := func(w http.ResponseWriter) {
		p4JSON(w, http.StatusNotFound, `{"error":"not found","code":"NOT_FOUND"}`)
	}
	write := func(w http.ResponseWriter, v any) {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		p4JSON(w, http.StatusOK, string(b))
	}

	srv.handle("GET /api/v1/workflows", func(w http.ResponseWriter, r *http.Request) {
		if failed(w, r) {
			return
		}
		q := r.URL.Query()
		page := []map[string]string{}
		for _, wf := range fx.Workflows {
			page = append(page, map[string]string{"name": wf.Name, "scope": wf.Scope, "description": "fixture"})
		}
		if off, err := strconv.Atoi(q.Get("offset")); err == nil && !fx.IgnoreOffset {
			page = page[min(off, len(page)):]
		}
		if lim, err := strconv.Atoi(q.Get("limit")); err == nil && !fx.IgnoreLimit && lim < len(page) {
			page = page[:lim]
		}
		write(w, page)
	})
	srv.handle("GET /api/v1/workflows/{name}", func(w http.ResponseWriter, r *http.Request) {
		if failed(w, r) {
			return
		}
		wf, ok := find(r.PathValue("name"), r.URL.Query().Get("workflowScope"))
		if !ok {
			notFound(w)
			return
		}
		p4JSON(w, http.StatusOK, wf.Files[manifestFileName])
	})
	srv.handle("GET /api/v1/workflows/{name}/files", func(w http.ResponseWriter, r *http.Request) {
		if failed(w, r) {
			return
		}
		name := r.PathValue("name")
		if name == libraryWorkflow {
			write(w, apidto.LibraryListing{Private: crKeys(fx.Lib["private"], ""), Shared: crKeys(fx.Lib["shared"], "")})
			return
		}
		wf, ok := find(name, r.URL.Query().Get("workflowScope"))
		if !ok {
			notFound(w)
			return
		}
		write(w, crKeys(wf.Files, manifestFileName))
	})
	srv.handle("GET /api/v1/workflows/{name}/files/{path...}", func(w http.ResponseWriter, r *http.Request) {
		if failed(w, r) {
			return
		}
		q := r.URL.Query()
		if q.Get("result") != "json" {
			t.Errorf("file reads must use the canonical result=json form: %s", r.URL)
		}
		name, rel := r.PathValue("name"), r.PathValue("path")
		var content, scope string
		var ok bool
		if name == libraryWorkflow {
			scope = q.Get("scope")
			content, ok = fx.Lib[scope][rel]
		} else {
			scope = q.Get("workflowScope")
			if wf, found := find(name, scope); found {
				content, ok = wf.Files[rel]
			}
		}
		if !ok {
			notFound(w)
			return
		}
		write(w, apidto.FileContent{Workflow: name, Path: rel, Scope: scope, Content: content})
	})
	return srv
}

func crWithPageSize(t *testing.T, n int) {
	t.Helper()
	prev := checkRefsPageSize
	checkRefsPageSize = n
	t.Cleanup(func() { checkRefsPageSize = prev })
}

func crWithRules(t *testing.T, removed []string, compat ...apiparity.CompatRule) {
	t.Helper()
	prev := checkRefsRuleSource
	checkRefsRuleSource = func() (checkRules, error) { return buildCheckRules(removed, compat) }
	t.Cleanup(func() { checkRefsRuleSource = prev })
}

func crManifest(name string) string {
	return `{"name":"` + name + `","nodes":[],"edges":[]}`
}

func crLine(kind, wf, scope, file string, line int, tool, token, conf string) string {
	return fmt.Sprintf(`{"kind":%q,"workflow":%q,"scope":%q,"file":%q,"line":%d,"tool":%q,"token":%q,"confidence":%q}`,
		kind, wf, scope, file, line, tool, token, conf)
}

type crMeta struct {
	CheckRefs *struct {
		Server    string
		Complete  bool
		Workflows []struct {
			Name, Scope string
			Files       int
		}
		Library struct {
			Private, Shared int
		}
		FilesScanned int
		Findings     int
		Rules        struct {
			RemovedTools, CompatRules int
		}
		Coverage string
	} `json:"checkRefs"`
}

// crMetaFrom returns the single checkRefs coverage line on stderr, or nil.
func crMetaFrom(t *testing.T, stderr string) *crMeta {
	t.Helper()
	var found *crMeta
	for _, l := range p4RawLines(stderr) {
		var m crMeta
		if json.Unmarshal([]byte(l), &m) == nil && m.CheckRefs != nil {
			require.Nil(t, found, "exactly one coverage line")
			found = &m
		}
	}
	return found
}

// crFindingsFixture: three workflows over two pages of size 2 (a private
// and a shared "wf-a" with the same name), an unlisted manifest with a
// finding, and one file in each library scope.
func crFindingsFixture() crFixture {
	return crFixture{
		Workflows: []crWF{
			{Name: "wf-a", Scope: "private", Files: map[string]string{
				manifestFileName: `{"name":"wf-a","description":"uses instance_subscribe","nodes":[],"edges":[]}`,
				"prompts/a.md":   "line one\nmcp__arbitron__system_subscribe\n",
			}},
			{Name: "wf-a", Scope: "shared", Files: map[string]string{
				manifestFileName: crManifest("wf-a"),
				"scripts/run.sh": "x\ny\nsystem_unsubscribe # old\n",
			}},
			{Name: "wf-b", Scope: "private", Files: map[string]string{
				manifestFileName: crManifest("wf-b"),
				"notes.md":       "nothing here\n",
			}},
		},
		Lib: map[string]map[string]string{
			"private": {"prompts/p.md": "instance_unsubscribe"},
			"shared":  {"prompts/s.md": "\n\nmcp__arbitron__instance_subscribe"},
		},
	}
}

func TestCommandTable_CheckRefsIsCLIOnly(t *testing.T) {
	cmd := p4FindCommand(t, "workflow", "check-refs")
	assert.Equal(t, MarkerCLIOnly, cmd.Marker)
	assert.Empty(t, cmd.Tool, "CLI-only: no parity row")
	require.Len(t, cmd.Args, 1)
	assert.Equal(t, Arg{Name: "dispositions", Type: "string", Description: "JSON file (or - for stdin) recording triaged candidate findings; confirmed findings are never retired", Source: SourceFlag, Flag: "dispositions", Dest: DestNone}, cmd.Args[0])
	require.NotNil(t, cmd.Run)
}

func TestCheckRefs_MalformedSuccessIsNeverClean(t *testing.T) {
	for _, tc := range []struct{ path, body string }{
		{"/api/v1/workflows", `null`},
		{"/api/v1/workflows/wf-a", `{}`},
		{"/api/v1/workflows/wf-a/files", `null`},
		{"/api/v1/workflows/@lib/files", `{}`},
		{"/api/v1/workflows/wf-a/files/workflow.json", `{}`},
		{"/api/v1/workflows/wf-a/files/workflow.json", `{"workflow":"wf-a","path":"workflow.json","scope":"private"}`},
		{"/api/v1/workflows/wf-a/files/workflow.json", `{"workflow":"wrong","path":"workflow.json","scope":"private","content":""}`},
		{"/api/v1/workflows/wf-a/files/workflow.json", `{"workflow":"wf-a","path":"workflow.json","content":""}`},
	} {
		t.Run(tc.path+tc.body, func(t *testing.T) {
			crWithRules(t, apiparity.RemovedTools())
			fx := crFindingsFixture()
			fx.Reply = func(r *http.Request) (string, bool) { return tc.body, r.URL.Path == tc.path }
			srv := newCRServer(t, fx)
			res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")
			require.Equal(t, ExitError, res.Code, res.Stderr)
			require.Empty(t, res.Stdout)
			require.Nil(t, crMetaFrom(t, res.Stderr), "malformed responses must never claim complete coverage")
		})
	}
}

func TestCheckRefs_CleanServerExits0WithEmptyStdoutAndCoverageMetadata(t *testing.T) {
	crWithRules(t, apiparity.RemovedTools())
	srv := newCRServer(t, crFixture{
		Workflows: []crWF{{Name: "clean", Scope: "private", Files: map[string]string{manifestFileName: crManifest("clean"), "prompts/hello.md": "hello there\n"}}},
		Lib:       map[string]map[string]string{},
	})

	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Empty(t, res.Stdout, "clean means empty stdout")
	require.Len(t, p4RawLines(res.Stderr), 1, "stderr is exactly the JSON coverage line")
	meta := crMetaFrom(t, res.Stderr)
	require.NotNil(t, meta)
	m := meta.CheckRefs
	assert.True(t, m.Complete)
	assert.Equal(t, srv.URL, m.Server)
	require.Len(t, m.Workflows, 1)
	assert.Equal(t, "clean", m.Workflows[0].Name)
	assert.Equal(t, "private", m.Workflows[0].Scope)
	assert.Equal(t, 2, m.Workflows[0].Files, "the manifest plus the listed file")
	assert.Equal(t, 2, m.FilesScanned)
	assert.Zero(t, m.Findings)
	assert.Equal(t, 4, m.Rules.RemovedTools)
	assert.Contains(t, m.Coverage, "DEP-SCAN-SCOPE")
}

func TestCheckRefs_ScansEveryPageBothScopesAndBothLibraries(t *testing.T) {
	crWithPageSize(t, 2)
	crWithRules(t, apiparity.RemovedTools())
	srv := newCRServer(t, crFindingsFixture())

	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")

	require.Equal(t, ExitRejected, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "FINDINGS", p4ErrorEnvelope(t, res.Stderr).Code)
	want := strings.Join([]string{
		crLine("removed_tool", "@lib", "private", "prompts/p.md", 1, "instance_unsubscribe", "instance_unsubscribe", "confirmed"),
		crLine("removed_tool", "@lib", "shared", "prompts/s.md", 3, "instance_subscribe", "instance_subscribe", "confirmed"),
		crLine("removed_tool", "wf-a", "private", "prompts/a.md", 2, "system_subscribe", "system_subscribe", "confirmed"),
		crLine("removed_tool", "wf-a", "private", "workflow.json", 1, "instance_subscribe", "instance_subscribe", "confirmed"),
		crLine("removed_tool", "wf-a", "shared", "scripts/run.sh", 3, "system_unsubscribe", "system_unsubscribe", "confirmed"),
	}, "\n") + "\n"
	assert.Equal(t, want, res.Stdout)

	var listQueries []string
	for _, r := range srv.requests() {
		if r.Path == "/api/v1/workflows" {
			listQueries = append(listQueries, r.Query)
		}
	}
	require.Len(t, listQueries, 2, "two windows, then a short page ends the walk")
	for i, q := range listQueries {
		parsed, err := url.ParseQuery(q)
		require.NoError(t, err)
		assert.Equal(t, "2", parsed.Get("limit"))
		assert.Equal(t, strconv.Itoa(i*2), parsed.Get("offset"))
	}
	meta := crMetaFrom(t, res.Stderr)
	require.NotNil(t, meta)
	assert.Equal(t, 8, meta.CheckRefs.FilesScanned)
	assert.Equal(t, 5, meta.CheckRefs.Findings)
	assert.Equal(t, 1, meta.CheckRefs.Library.Private)
	assert.Equal(t, 1, meta.CheckRefs.Library.Shared)
	require.Len(t, meta.CheckRefs.Workflows, 3)
	assert.Equal(t, []string{"wf-a/private", "wf-a/shared", "wf-b/private"}, []string{
		meta.CheckRefs.Workflows[0].Name + "/" + meta.CheckRefs.Workflows[0].Scope,
		meta.CheckRefs.Workflows[1].Name + "/" + meta.CheckRefs.Workflows[1].Scope,
		meta.CheckRefs.Workflows[2].Name + "/" + meta.CheckRefs.Workflows[2].Scope,
	})
}

func TestCheckRefs_ServerThatIgnoresOffsetIsAnError(t *testing.T) {
	crWithPageSize(t, 2)
	crWithRules(t, apiparity.RemovedTools())
	fx := crFindingsFixture()
	fx.Workflows = fx.Workflows[:2] // exactly one full page, served again for offset=2
	fx.IgnoreOffset = true
	srv := newCRServer(t, fx)

	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")

	require.Equal(t, ExitError, res.Code, "stderr: %s", res.Stderr)
	env := p4ErrorEnvelope(t, res.Stderr)
	assert.Equal(t, "INTERNAL", env.Code)
	assert.Contains(t, env.Message, "offset")
	assert.Empty(t, res.Stdout)
	assert.Nil(t, crMetaFrom(t, res.Stderr), "an incomplete scan never claims coverage")
	n := 0
	for _, r := range srv.requests() {
		if r.Path == "/api/v1/workflows" {
			n++
		}
	}
	assert.Equal(t, 2, n, "the repeated first page stops the walk at once")
}

func TestCheckRefs_ServerThatIgnoresLimitIsAnError(t *testing.T) {
	crWithPageSize(t, 2)
	crWithRules(t, apiparity.RemovedTools())
	fx := crFindingsFixture()
	fx.IgnoreLimit = true
	srv := newCRServer(t, fx)

	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")

	require.Equal(t, ExitError, res.Code, "stderr: %s", res.Stderr)
	env := p4ErrorEnvelope(t, res.Stderr)
	assert.Equal(t, "INTERNAL", env.Code)
	assert.Contains(t, env.Message, "limit")
	assert.Empty(t, res.Stdout)
}

func TestCheckRefs_AmbiguousScopeIsAnError(t *testing.T) {
	crWithRules(t, apiparity.RemovedTools())
	fx := crFindingsFixture()
	fx.Workflows = append(fx.Workflows, crWF{Name: "legacy", Scope: "", Files: map[string]string{manifestFileName: crManifest("legacy")}})
	srv := newCRServer(t, fx)

	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")

	require.Equal(t, ExitError, res.Code, "stderr: %s", res.Stderr)
	env := p4ErrorEnvelope(t, res.Stderr)
	assert.Equal(t, "INTERNAL", env.Code)
	assert.Contains(t, env.Message, "legacy")
	assert.Empty(t, res.Stdout)
}

func TestCheckRefs_FailedReadIsNeverClean(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		exit   int
		names  string
		match  func(r *http.Request) bool
	}{
		{"workflow file 500", 500, ExitUnavailable, "prompts/a.md", func(r *http.Request) bool {
			return r.URL.Path == "/api/v1/workflows/wf-a/files/prompts/a.md"
		}},
		{"unlisted manifest 404", 404, ExitNotFound, "workflow.json", func(r *http.Request) bool {
			return r.URL.Path == "/api/v1/workflows/wf-b/files/workflow.json"
		}},
		{"shared library 403", 403, ExitAuth, "prompts/s.md", func(r *http.Request) bool {
			return strings.HasPrefix(r.URL.Path, "/api/v1/workflows/@lib/files/") && r.URL.Query().Get("scope") == "shared"
		}},
		{"shared definition 404", 404, ExitNotFound, "wf-a (shared)", func(r *http.Request) bool {
			return r.URL.Path == "/api/v1/workflows/wf-a" && r.URL.Query().Get("workflowScope") == "shared"
		}},
		{"file list 503", 503, ExitUnavailable, "wf-b (private)", func(r *http.Request) bool {
			return r.URL.Path == "/api/v1/workflows/wf-b/files"
		}},
		{"library list 500", 500, ExitUnavailable, "@lib", func(r *http.Request) bool {
			return r.URL.Path == "/api/v1/workflows/@lib/files"
		}},
		{"workflow list 500", 500, ExitUnavailable, "workflows", func(r *http.Request) bool {
			return r.URL.Path == "/api/v1/workflows"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			crWithRules(t, apiparity.RemovedTools())
			fx := crFindingsFixture()
			fx.Fail = func(r *http.Request) int {
				if tc.match(r) {
					return tc.status
				}
				return 0
			}
			srv := newCRServer(t, fx)

			res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")

			require.Equal(t, tc.exit, res.Code, "stderr: %s", res.Stderr)
			assert.Empty(t, res.Stdout, "no partial findings")
			assert.Nil(t, crMetaFrom(t, res.Stderr), "no coverage line for an incomplete scan")
			env := p4ErrorEnvelope(t, res.Stderr)
			assert.Equal(t, crCodeFor(tc.status), env.Code)
			assert.Contains(t, env.Message, tc.names, "the error names what could not be read")
		})
	}
}

func TestCheckRefs_CandidateObsoleteKeyStaysVisibleAcrossFiles(t *testing.T) {
	crWithRules(t, nil,
		apiparity.CompatRule{Tool: "interactive_send_message", Kind: "removed_key", Path: "$.legacyAck"},
		apiparity.CompatRule{Tool: "interactive_send_message", Kind: "changed_envelope", Path: "$", Note: "202 receipt"},
	)
	srv := newCRServer(t, crFixture{
		Workflows: []crWF{{Name: "keys", Scope: "private", Files: map[string]string{
			manifestFileName: crManifest("keys"),
			"a.md":           "read legacyAck from the reply\n",
			"b.md":           "call mcp__arbitron__interactive_send_message\n",
			"c.md":           "interactive_send_message\nlegacyAck\n",
		}}},
		Lib: map[string]map[string]string{},
	})

	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")

	require.Equal(t, ExitRejected, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, strings.Join([]string{
		crLine("obsolete_field", "keys", "private", "a.md", 1, "interactive_send_message", "legacyAck", "candidate"),
		crLine("changed_response", "keys", "private", "b.md", 1, "interactive_send_message", "interactive_send_message", "candidate"),
		crLine("changed_response", "keys", "private", "c.md", 1, "interactive_send_message", "interactive_send_message", "candidate"),
		crLine("obsolete_field", "keys", "private", "c.md", 2, "interactive_send_message", "legacyAck", "confirmed"),
	}, "\n")+"\n", res.Stdout, "a.md stays a candidate although b.md names the tool")
}

func TestCheckRefs_PerformsOnlyGETs(t *testing.T) {
	crWithPageSize(t, 2)
	crWithRules(t, apiparity.RemovedTools())
	srv := newCRServer(t, crFindingsFixture())

	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")

	require.Equal(t, ExitRejected, res.Code, "stderr: %s", res.Stderr)
	reqs := srv.requests()
	require.NotEmpty(t, reqs)
	for _, r := range reqs {
		assert.Equal(t, http.MethodGet, r.Method, "check-refs is read-only: %s", r.label())
		assert.False(t, r.Upgrade)
		assert.Empty(t, r.Body)
	}
}

func TestCheckRefs_RejectsArgumentsWithoutNetwork(t *testing.T) {
	srv := newP4Server(t)

	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs", "extra")

	require.Equal(t, ExitUsage, res.Code, "stderr: %s", res.Stderr)
	assert.Empty(t, srv.requests())
}

func TestCheckRefs_ServerDownExits6(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	base := dead.URL
	dead.Close()

	res := p4Run(t, base, p4Opts{}, "workflow", "check-refs")

	require.Equal(t, ExitUnavailable, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "UNREACHABLE", p4ErrorEnvelope(t, res.Stderr).Code)
	assert.Empty(t, res.Stdout)
}

func TestCheckRefs_InterruptExits130(t *testing.T) {
	crWithRules(t, apiparity.RemovedTools())
	fx := crFindingsFixture()
	fx.Fail = func(r *http.Request) int {
		if strings.Contains(r.URL.Path, "/files/") {
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
			return http.StatusServiceUnavailable
		}
		return 0
	}
	srv := newCRServer(t, fx)
	interrupt := make(chan struct{})
	p4CloseWhen(interrupt, func() bool {
		for _, r := range srv.requests() {
			if strings.Contains(r.Path, "/files/") {
				return true
			}
		}
		return false
	})

	res := p4Run(t, srv.URL, p4Opts{Interrupt: interrupt}, "workflow", "check-refs")

	require.Equal(t, ExitInterrupted, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "INTERRUPTED", p4ErrorEnvelope(t, res.Stderr).Code)
	assert.Empty(t, res.Stdout)
}
