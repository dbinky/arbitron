package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/arbitron/arbitron/adapter/arbcli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
)

// checkRefsStack is the real started composition root, served through
// NewRouterFromDeps behind a recorder of every request line.
type checkRefsStack struct {
	ds        *domainStack
	srv       *httptest.Server
	workspace string
	mu        sync.Mutex
	requests  []string
}

func (s *checkRefsStack) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// bootCheckRefsStack lets seed write workflow and library content into the
// workspace BEFORE the domain starts, then serves the real router.
func bootCheckRefsStack(t *testing.T, seed func(workspace string)) *checkRefsStack {
	t.Helper()
	root := t.TempDir()
	workspace := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspace, 0o700))
	seed(workspace)
	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspace) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n"
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	ds, err := initStartedDomain(context.Background(), configPath)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })

	st := &checkRefsStack{ds: ds, workspace: workspace}
	router := adapthttp.NewRouterFromDeps(ds.httpDeps())
	st.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		st.requests = append(st.requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		st.mu.Unlock()
		router.ServeHTTP(w, r)
	}))
	t.Cleanup(st.srv.Close)
	return st
}

func crWrite(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func crPrivate(workspace string, parts ...string) string {
	return filepath.Join(append([]string{workspace, "users", localDefaultUser.String()}, parts...)...)
}

func crShared(workspace string, parts ...string) string {
	return filepath.Join(append([]string{workspace, "shared"}, parts...)...)
}

func crE2EManifest(name string) string {
	return fmt.Sprintf(`{"name":%q,"nodes":[{"id":"n1","type":"transform","entrypoint":true,"config":{"operations":[]}}],"edges":[]}`, name)
}

type crE2EFinding struct {
	Kind       string `json:"kind"`
	Workflow   string `json:"workflow"`
	Scope      string `json:"scope"`
	File       string `json:"file"`
	Line       int    `json:"line"`
	Tool       string `json:"tool"`
	Token      string `json:"token"`
	Confidence string `json:"confidence"`
}

func crFindings(t *testing.T, stdout string) []crE2EFinding {
	t.Helper()
	var out []crE2EFinding
	for _, l := range strings.Split(stdout, "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		var f crE2EFinding
		dec := json.NewDecoder(strings.NewReader(l))
		dec.DisallowUnknownFields()
		require.NoError(t, dec.Decode(&f), "finding line: %q", l)
		out = append(out, f)
	}
	return out
}

type crE2EUnscannedRule struct {
	Tool string `json:"tool"`
	Kind string `json:"kind"`
	Path string `json:"path"`
}

type crE2EMeta struct {
	CheckRefs *struct {
		Complete  bool `json:"complete"`
		Workflows []struct {
			Name  string `json:"name"`
			Scope string `json:"scope"`
		} `json:"workflows"`
		Library struct {
			Private int `json:"private"`
			Shared  int `json:"shared"`
		} `json:"library"`
		UnscannedRules []crE2EUnscannedRule `json:"unscanned_rules"`
		Coverage       string               `json:"coverage"`
	} `json:"checkRefs"`
}

func crE2EMetaFrom(t *testing.T, stderr string) crE2EMeta {
	t.Helper()
	for _, l := range strings.Split(stderr, "\n") {
		var m crE2EMeta
		if json.Unmarshal([]byte(l), &m) == nil && m.CheckRefs != nil {
			return m
		}
	}
	t.Fatalf("no checkRefs coverage line on stderr: %q", stderr)
	return crE2EMeta{}
}

// crKey mirrors the scanner's documented key rule: the last "."/"/" segment
// of a compatibility path, "$" and any "[...]" suffix stripped.
func crKey(path string) string {
	segs := strings.FieldsFunc(path, func(r rune) bool { return r == '.' || r == '/' })
	if len(segs) == 0 {
		return ""
	}
	k := strings.TrimPrefix(segs[len(segs)-1], "$")
	k, _, _ = strings.Cut(k, "[")
	return k
}

func TestArbCheckRefsE2E_CleanServerExits0WithCoverageOnStderr(t *testing.T) {
	manifest := crE2EManifest("clean-wf")
	words := map[string]bool{}
	for _, w := range regexp.MustCompile(`[A-Za-z0-9_]+`).FindAllString(manifest, -1) {
		words[w] = true
	}
	for _, r := range apiparity.CompatibilityRules() {
		require.False(t, words[r.Tool], "the clean manifest must not name a compatibility rule's tool: %+v", r)
	}
	st := bootCheckRefsStack(t, func(ws string) {
		crWrite(t, crPrivate(ws, "clean-wf", "workflow.json"), manifest)
	})

	stdout, stderr, code := runArb(t, st.srv.URL, "", nil, "workflow", "check-refs")

	require.Equal(t, 0, code, "stderr: %s", stderr)
	assert.Empty(t, stdout)
	meta := crE2EMetaFrom(t, stderr)
	assert.True(t, meta.CheckRefs.Complete)
	require.Len(t, meta.CheckRefs.Workflows, 1)
	assert.Equal(t, "clean-wf", meta.CheckRefs.Workflows[0].Name)
	assert.Equal(t, "private", meta.CheckRefs.Workflows[0].Scope)
	assert.Contains(t, meta.CheckRefs.Coverage, "DEP-SCAN-SCOPE")
	var wantUnscanned []crE2EUnscannedRule
	for _, r := range apiparity.CompatibilityRules() {
		if r.Tool == "*" {
			wantUnscanned = append(wantUnscanned, crE2EUnscannedRule{Tool: r.Tool, Kind: r.Kind, Path: r.Path})
		}
	}
	require.NotEmpty(t, wantUnscanned)
	assert.Equal(t, wantUnscanned, meta.CheckRefs.UnscannedRules, "the real embedded wildcard rules reach stderr without being misreported as scanned")
}

func TestArbCheckRefsE2E_SeededRemovedToolsInBothScopesAndLibrariesExit5(t *testing.T) {
	seeded := map[string]string{}
	st := bootCheckRefsStack(t, func(ws string) {
		seeded[crPrivate(ws, "refs-wf", "workflow.json")] = crE2EManifest("refs-wf")
		seeded[crPrivate(ws, "refs-wf", "prompts", "review.md")] = "Watch it.\nThen call mcp__arbitron__instance_subscribe for progress.\n"
		seeded[crShared(ws, "refs-wf", "workflow.json")] = crE2EManifest("refs-wf")
		seeded[crShared(ws, "refs-wf", "scripts", "follow.sh")] = "#!/bin/sh\n# legacy: system_unsubscribe\n"
		seeded[crPrivate(ws, "_lib", "prompts", "private.md")] = "instance_unsubscribe\n"
		seeded[crShared(ws, "_lib", "notes", "shared.md")] = "a\nb\nsystem_subscribe here\n"
		for p, c := range seeded {
			crWrite(t, p, c)
		}
	})
	// Startup migrates manifests lacking stable workflow IDs. Snapshot the
	// started stack, so this assertion measures the scan rather than boot.
	for p := range seeded {
		before, err := os.ReadFile(p)
		require.NoError(t, err)
		seeded[p] = string(before)
	}

	stdout, stderr, code := runArb(t, st.srv.URL, "", nil, "workflow", "check-refs")

	require.Equal(t, 5, code, "stderr: %s", stderr)
	assert.Equal(t, "FINDINGS", arbStderrCode(t, stderr))
	var removed []crE2EFinding
	for _, f := range crFindings(t, stdout) {
		if f.Kind == "removed_tool" {
			removed = append(removed, f)
		}
	}
	assert.ElementsMatch(t, []crE2EFinding{
		{"removed_tool", "refs-wf", "private", "prompts/review.md", 2, "instance_subscribe", "instance_subscribe", "confirmed"},
		{"removed_tool", "refs-wf", "shared", "scripts/follow.sh", 2, "system_unsubscribe", "system_unsubscribe", "confirmed"},
		{"removed_tool", "@lib", "private", "prompts/private.md", 1, "instance_unsubscribe", "instance_unsubscribe", "confirmed"},
		{"removed_tool", "@lib", "shared", "notes/shared.md", 3, "system_subscribe", "system_subscribe", "confirmed"},
	}, removed, "same-name private and shared workflows and both library scopes are scanned")
	assert.NotContains(t, stdout, "progress", "never echo source lines")

	meta := crE2EMetaFrom(t, stderr)
	assert.True(t, meta.CheckRefs.Complete)
	var scopes []string
	for _, w := range meta.CheckRefs.Workflows {
		scopes = append(scopes, w.Name+"/"+w.Scope)
	}
	assert.ElementsMatch(t, []string{"refs-wf/private", "refs-wf/shared"}, scopes)
	assert.Equal(t, 1, meta.CheckRefs.Library.Private)
	assert.Equal(t, 1, meta.CheckRefs.Library.Shared)

	var lists int
	for _, line := range st.seen() {
		assert.True(t, strings.HasPrefix(line, "GET "), "check-refs is read-only: %s", line)
		if strings.HasPrefix(line, "GET /api/v1/workflows?") {
			lists++
			assert.Contains(t, line, "limit=100")
			assert.Contains(t, line, "offset=0")
		}
	}
	assert.Equal(t, 1, lists, "one short page ends the real paged walk")
	for p, c := range seeded {
		got, err := os.ReadFile(p)
		require.NoError(t, err)
		assert.Equal(t, c, string(got), "no writes: %s", p)
	}
}

func TestArbCheckRefsE2E_CompatRulesYieldConfirmedCandidateAndChangedFindings(t *testing.T) {
	var keyRule, changedRule *apiparity.CompatRule
	for _, r := range apiparity.CompatibilityRules() {
		switch r.Kind {
		case "removed_key", "renamed_key":
			// A key that is still an argument of its tool is never confirmed:
			// pick a response key that can be.
			if keyRule == nil && strings.HasPrefix(r.Path, "$") && !crToolArg(r.Tool, crKey(r.Path)) {
				keyRule = &r
			}
		case "changed_value", "changed_envelope":
			if changedRule == nil && r.Tool != "*" {
				changedRule = &r
			}
		}
	}
	require.NotNil(t, keyRule, "the frozen rules must contain an obsolete-key rule")
	require.NotNil(t, changedRule, "the frozen rules must contain a changed-response rule")
	key := crKey(keyRule.Path)
	st := bootCheckRefsStack(t, func(ws string) {
		crWrite(t, crPrivate(ws, "rules-wf", "workflow.json"), crE2EManifest("rules-wf"))
		crWrite(t, crPrivate(ws, "rules-wf", "prompts", "keys.md"), key+"\nsee "+keyRule.Tool+"\n")
		crWrite(t, crPrivate(ws, "rules-wf", "prompts", "orphan.md"), key+"\n")
		crWrite(t, crPrivate(ws, "rules-wf", "prompts", "changed.md"), "uses mcp__arbitron__"+changedRule.Tool+"\n")
		crWrite(t, crShared(ws, "rules-wf", "workflow.json"), crE2EManifest("rules-wf"))
		crWrite(t, crShared(ws, "rules-wf", "prompts", "orphan.md"), key+"\n")
		crWrite(t, crPrivate(ws, "other-wf", "workflow.json"), crE2EManifest("other-wf"))
		crWrite(t, crPrivate(ws, "other-wf", "prompts", "orphan.md"), key+"\n")
		crWrite(t, crPrivate(ws, "_lib", "a.md"), key+"\n")
		crWrite(t, crPrivate(ws, "_lib", "z.md"), "mcp__arbitron__"+keyRule.Tool+"\n")
		crWrite(t, crShared(ws, "_lib", "orphan.md"), key+"\n")
	})

	stdout, stderr, code := runArb(t, st.srv.URL, "", nil, "workflow", "check-refs")

	require.Equal(t, 5, code, "stderr: %s", stderr)
	got := crFindings(t, stdout)
	assert.Contains(t, got, crE2EFinding{"obsolete_field", "rules-wf", "private", "prompts/keys.md", 1, keyRule.Tool, key, "confirmed"})
	assert.Contains(t, got, crE2EFinding{"obsolete_field", "rules-wf", "private", "prompts/orphan.md", 1, keyRule.Tool, key, "candidate"},
		"the key without its tool in the same file stays visible as a candidate")
	assert.Contains(t, got, crE2EFinding{"changed_response", "rules-wf", "private", "prompts/changed.md", 1, changedRule.Tool, changedRule.Tool, "candidate"})
	assert.Contains(t, got, crE2EFinding{"obsolete_field", "@lib", "private", "a.md", 1, keyRule.Tool, key, "candidate"})
	for _, f := range got {
		if f.Kind == "obsolete_field" && f.Tool == keyRule.Tool {
			assert.Equal(t, "private", f.Scope, "a tool name in private content must not activate a shared unit")
			assert.NotEqual(t, "other-wf", f.Workflow, "a tool name must not activate a different workflow")
		}
	}
	for _, request := range st.seen() {
		assert.True(t, strings.HasPrefix(request, "GET "), request)
	}
}

// crToolArg reports whether name is a current MCP argument of tool, per the
// arb command table (which the parity guard keeps equal to the MCP schemas).
func crToolArg(tool, name string) bool {
	for _, c := range arbcli.CommandTable() {
		if c.Tool != tool {
			continue
		}
		for _, a := range c.Args {
			if a.Name == name {
				return true
			}
		}
	}
	return false
}

// G-43: GET /workflows skips a folder whose manifest the server cannot load
// (malformed JSON or an I/O error), so check-refs never sees it. The scan
// cannot report the folder itself, so its coverage statement must name the
// exclusion instead of implying that complete:true covers every folder.
func TestArbCheckRefsE2E_UnloadableWorkflowFolderIsNamedInCoverage(t *testing.T) {
	removed := apiparity.RemovedTools()
	require.NotEmpty(t, removed)
	st := bootCheckRefsStack(t, func(ws string) {
		crWrite(t, crPrivate(ws, "good-wf", "workflow.json"), crE2EManifest("good-wf"))
		crWrite(t, crPrivate(ws, "broken-wf", "workflow.json"), `{"name":"broken-wf","nodes":[`)
		crWrite(t, crPrivate(ws, "broken-wf", "prompt.md"), "call mcp__arbitron__"+removed[0]+"\n")
	})

	stdout, stderr, code := runArb(t, st.srv.URL, "", nil, "workflow", "check-refs")

	require.Equal(t, 0, code, "stderr: %s", stderr)
	assert.Empty(t, stdout, "the unloadable folder is not listed, so its reference is not scanned")
	meta := crE2EMetaFrom(t, stderr)
	require.Len(t, meta.CheckRefs.Workflows, 1)
	assert.Equal(t, "good-wf", meta.CheckRefs.Workflows[0].Name)
	assert.Contains(t, meta.CheckRefs.Coverage, "manifest the server cannot load",
		"the coverage statement names the unlisted-folder exclusion")
	assert.Contains(t, meta.CheckRefs.Coverage, "complete:true does not cover them")
	assert.NotContains(t, meta.CheckRefs.Coverage, "In local mode this is complete coverage.",
		"local mode is complete only for the folders the server can load")
}
