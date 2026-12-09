package arbcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

func crDispositionFixture() crFixture {
	return crFixture{
		Workflows: []crWF{{Name: "notify", Scope: "private", Files: map[string]string{
			manifestFileName: `{"name":"notify","inputs":[{"name":"teams_webhook_url","type":"string"}],"nodes":[],"edges":[]}`,
			"scripts/n.sh":   "system_settings_update teams_webhook_url\n",
		}}},
		Lib: map[string]map[string]string{},
	}
}

func crDispositionRules(t *testing.T) {
	crWithRules(t, nil, apiparity.CompatRule{Tool: "system_settings_update", Kind: "renamed_key", Path: "args.teams_webhook_url", Replacement: "args.teamsWebhookUrl"})
}

func writeDispositions(t *testing.T, ds []refDisposition) string {
	t.Helper()
	b, err := json.Marshal(dispositionFile{Dispositions: ds})
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "dispositions.json")
	require.NoError(t, os.WriteFile(p, b, 0o600))
	return p
}

type crDispMeta struct {
	CheckRefs struct {
		Findings      int `json:"findings"`
		Dispositioned int `json:"dispositioned"`
	} `json:"checkRefs"`
}

func crDispMetaFrom(t *testing.T, stderr string) crDispMeta {
	t.Helper()
	for _, l := range p4RawLines(stderr) {
		var m crDispMeta
		if json.Unmarshal([]byte(l), &m) == nil && strings.Contains(l, `"checkRefs"`) {
			return m
		}
	}
	require.Fail(t, "no checkRefs coverage line", stderr)
	return crDispMeta{}
}

// Happy: a recorded candidate is retired and the scan is clean.
func TestCheckRefsDispositions_RetireRecordedCandidate(t *testing.T) {
	crDispositionRules(t)
	srv := newCRServer(t, crFixture{
		Workflows: []crWF{{Name: "notify", Scope: "private", Files: map[string]string{
			manifestFileName: `{"name":"notify","inputs":[{"name":"teams_webhook_url","type":"string"}],"nodes":[],"edges":[]}`,
			"tool.md":        "system_settings_update\n",
		}}},
		Lib: map[string]map[string]string{},
	})
	without := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")
	require.Equal(t, ExitRejected, without.Code, "the candidate is reported without a disposition: %s", without.Stderr)
	require.Equal(t, crLine("obsolete_field", "notify", "private", manifestFileName, 1, "system_settings_update", "teams_webhook_url", "candidate")+"\n", without.Stdout)

	path := writeDispositions(t, []refDisposition{{Kind: "obsolete_field", Workflow: "notify", Scope: "private", File: manifestFileName, Tool: "system_settings_update", Token: "teams_webhook_url", Reason: "workflow input variable name, not an MCP argument"}})
	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs", "--dispositions", path)

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Empty(t, res.Stdout)
	m := crDispMetaFrom(t, res.Stderr)
	assert.Zero(t, m.CheckRefs.Findings)
	assert.Equal(t, 1, m.CheckRefs.Dispositioned)
}

// Failure: a confirmed finding (tool named in the same file) is never retired.
func TestCheckRefsDispositions_NeverRetireConfirmed(t *testing.T) {
	crDispositionRules(t)
	srv := newCRServer(t, crDispositionFixture())
	path := writeDispositions(t, []refDisposition{
		{Kind: "obsolete_field", Workflow: "notify", Scope: "private", File: manifestFileName, Tool: "system_settings_update", Token: "teams_webhook_url", Reason: "input variable"},
		{Kind: "obsolete_field", Workflow: "notify", Scope: "private", File: "scripts/n.sh", Tool: "system_settings_update", Token: "teams_webhook_url", Reason: "attempted suppression of a confirmed finding"},
	})
	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs", "--dispositions", path)

	require.Equal(t, ExitRejected, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, crLine("obsolete_field", "notify", "private", "scripts/n.sh", 1, "system_settings_update", "teams_webhook_url", "confirmed")+"\n", res.Stdout)
	m := crDispMetaFrom(t, res.Stderr)
	assert.Equal(t, 1, m.CheckRefs.Findings)
	assert.Equal(t, 1, m.CheckRefs.Dispositioned)
}

// Edge: the key ignores line numbers but honours scope — a shared copy is not
// retired by a private record.
func TestCheckRefsDispositions_ScopeIsPartOfTheKey(t *testing.T) {
	crDispositionRules(t)
	srv := newCRServer(t, crFixture{
		Workflows: []crWF{{Name: "notify", Scope: "shared", Files: map[string]string{
			manifestFileName: "\n\n" + `{"name":"notify","inputs":[{"name":"teams_webhook_url"}],"nodes":[],"edges":[]}`,
			"tool.md":        "system_settings_update\n",
		}}},
		Lib: map[string]map[string]string{},
	})
	path := writeDispositions(t, []refDisposition{{Kind: "obsolete_field", Workflow: "notify", Scope: "private", File: manifestFileName, Tool: "system_settings_update", Token: "teams_webhook_url", Reason: "input variable"}})
	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs", "--dispositions", path)

	require.Equal(t, ExitRejected, res.Code)
	assert.Equal(t, crLine("obsolete_field", "notify", "shared", manifestFileName, 3, "system_settings_update", "teams_webhook_url", "candidate")+"\n", res.Stdout)
}

// Error: malformed or incomplete files are usage errors with no request sent.
func TestCheckRefsDispositions_InvalidFileIsUsageErrorBeforeAnyRequest(t *testing.T) {
	crDispositionRules(t)
	cases := map[string]string{
		"not json":       "{",
		"null":           `null`,
		"missing array":  `{}`,
		"null array":     `{"dispositions":null}`,
		"not object":     `[]`,
		"trailing JSON":  `{"dispositions":[]} {}`,
		"trailing junk":  `{"dispositions":[]} trailing`,
		"unknown field":  `{"dispositions":[],"extra":1}`,
		"missing token":  `{"dispositions":[{"kind":"obsolete_field","workflow":"w","scope":"private","file":"f","tool":"t","reason":"r"}]}`,
		"missing reason": `{"dispositions":[{"kind":"obsolete_field","workflow":"w","scope":"private","file":"f","tool":"t","token":"x","reason":"  "}]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			srv := newCRServer(t, crDispositionFixture())
			p := filepath.Join(t.TempDir(), "d.json")
			require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
			res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs", "--dispositions", p)
			require.Equal(t, ExitUsage, res.Code, "stderr: %s", res.Stderr)
			assert.Equal(t, "USAGE", p4ErrorEnvelope(t, res.Stderr).Code)
			assert.Empty(t, srv.requests(), "usage errors send no request")
		})
	}
	srv := newCRServer(t, crDispositionFixture())
	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs", "--dispositions", filepath.Join(t.TempDir(), "missing.json"))
	require.Equal(t, ExitUsage, res.Code)
	assert.Empty(t, srv.requests())
}

// Edge: "-" reads the file from stdin.
func TestCheckRefsDispositions_ReadsStdin(t *testing.T) {
	crDispositionRules(t)
	srv := newCRServer(t, crFixture{
		Workflows: []crWF{{Name: "notify", Scope: "private", Files: map[string]string{
			manifestFileName: `{"name":"notify","inputs":[{"name":"teams_webhook_url"}],"nodes":[],"edges":[]}`,
			"tool.md":        "system_settings_update\n",
		}}},
		Lib: map[string]map[string]string{},
	})
	body := `{"dispositions":[{"kind":"obsolete_field","workflow":"notify","scope":"private","file":"workflow.json","tool":"system_settings_update","token":"teams_webhook_url","reason":"input variable"}]}`
	without := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")
	require.Equal(t, ExitRejected, without.Code, without.Stderr)
	require.Equal(t, crLine("obsolete_field", "notify", "private", manifestFileName, 1, "system_settings_update", "teams_webhook_url", "candidate")+"\n", without.Stdout)
	res := p4Run(t, srv.URL, p4Opts{Stdin: body}, "workflow", "check-refs", "--dispositions", "-")
	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Empty(t, res.Stdout)
	assert.Equal(t, 1, crDispMetaFrom(t, res.Stderr).CheckRefs.Dispositioned)
}
