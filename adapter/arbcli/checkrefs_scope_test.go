package arbcli

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

func TestCheckRefs_ObsoleteFieldsRequireToolInSameScanUnit(t *testing.T) {
	crWithRules(t, nil, apiparity.CompatRule{Tool: "instance_cancel", Kind: "removed_key", Path: "$.id"})
	srv := newCRServer(t, crFixture{
		Workflows: []crWF{
			{Name: "same", Scope: "private", Files: map[string]string{
				manifestFileName: `{"name":"same","tool":"mcp__server__instance_cancel"}`,
				"a.md":           "id\n",
				"b.md":           "instance_cancel id\n",
			}},
			{Name: "same", Scope: "shared", Files: map[string]string{
				manifestFileName: crManifest("same"), "a.md": "id\n",
			}},
			{Name: "other", Scope: "private", Files: map[string]string{
				manifestFileName: crManifest("other"), "a.md": "id\n",
			}},
		},
		Lib: map[string]map[string]string{
			"private": {"a.md": "id\n", "z.md": "mcp__server__instance_cancel\n"},
			"shared":  {"a.md": "id\n"},
		},
	})
	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")
	require.Equal(t, ExitRejected, res.Code, res.Stderr)
	assert.Equal(t, strings.Join([]string{
		crLine("obsolete_field", "@lib", "private", "a.md", 1, "instance_cancel", "id", "candidate"),
		crLine("obsolete_field", "same", "private", "a.md", 1, "instance_cancel", "id", "candidate"),
		crLine("obsolete_field", "same", "private", "b.md", 1, "instance_cancel", "id", "confirmed"),
	}, "\n")+"\n", res.Stdout, "tool names must not leak between workflows, workflow scopes, or library scopes")
	meta := crMetaFrom(t, res.Stderr)
	require.NotNil(t, meta)
	assert.True(t, meta.CheckRefs.Complete)
	assert.Equal(t, 10, meta.CheckRefs.FilesScanned)
	for _, r := range srv.requests() {
		assert.Equal(t, http.MethodGet, r.Method)
	}
}

func TestBuildCheckRules_WildcardsOnlyForChangedResponses(t *testing.T) {
	for _, kind := range []string{"changed_value", "changed_envelope"} {
		t.Run(kind, func(t *testing.T) {
			rules, err := buildCheckRules(nil, []apiparity.CompatRule{{Tool: "*", Kind: kind, Path: "$"}})
			require.NoError(t, err)
			assert.Equal(t, 1, rules.compatCount)
			assert.Empty(t, scanContent(crSrc, "instance_get id * mcp__server__instance_get", rules))
		})
	}
	for _, kind := range []string{"removed_key", "renamed_key", "unknown"} {
		_, err := buildCheckRules(nil, []apiparity.CompatRule{{Tool: "*", Kind: kind, Path: "$.id"}})
		require.Error(t, err, kind)
	}
}

func TestCheckRefs_WildcardCoverageGolden(t *testing.T) {
	crWithRules(t, nil,
		apiparity.CompatRule{Tool: "*", Kind: "changed_envelope", Path: "$", Note: "not source content"},
		apiparity.CompatRule{Tool: "*", Kind: "changed_value", Path: "$.state"},
	)
	srv := newCRServer(t, crFixture{Workflows: []crWF{{Name: "clean", Scope: "private", Files: map[string]string{manifestFileName: crManifest("clean")}}}})
	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")
	require.Equal(t, ExitOK, res.Code, res.Stderr)
	require.Empty(t, res.Stdout)
	want := `{"checkRefs":{"server":` + strconv.Quote(srv.URL) + `,"complete":true,"workflows":[{"name":"clean","scope":"private","files":1}],"library":{"private":0,"shared":0},"filesScanned":1,"findings":0,"dispositioned":0,"rules":{"removedTools":0,"compatRules":2},"unscanned_rules":[{"tool":"*","kind":"changed_envelope","path":"$"},{"tool":"*","kind":"changed_value","path":"$.state"}],"coverage":` + strconv.Quote(checkRefsCoverage) + `}}` + "\n"
	assert.Equal(t, want, res.Stderr)
}

func TestCheckRefs_FrozenWildcardRulesReachCoverageSink(t *testing.T) {
	// No rule-source override: exercise the embedded production producer.
	srv := newCRServer(t, crFixture{Workflows: []crWF{{Name: "clean", Scope: "private", Files: map[string]string{
		manifestFileName: `{"name":"clean","nodes":[{"id":"n1","type":"transform"}],"edges":[]}`,
	}}}})
	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")
	require.Equal(t, ExitOK, res.Code, res.Stderr)
	require.Empty(t, res.Stdout)
	var meta struct {
		CheckRefs struct {
			Unscanned []struct{ Tool, Kind, Path string } `json:"unscanned_rules"`
			Rules     struct{ CompatRules int }
		} `json:"checkRefs"`
	}
	require.NoError(t, json.Unmarshal([]byte(res.Stderr), &meta))
	rules := apiparity.CompatibilityRules()
	assert.Equal(t, len(rules), meta.CheckRefs.Rules.CompatRules)
	var want []struct{ Tool, Kind, Path string }
	for _, r := range rules {
		if r.Tool == "*" {
			want = append(want, struct{ Tool, Kind, Path string }{r.Tool, r.Kind, r.Path})
		}
	}
	require.NotEmpty(t, want, "the frozen producer must supply the unscanned rule")
	assert.Equal(t, want, meta.CheckRefs.Unscanned)
}
