package arbcli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

func crRules(t *testing.T, removed []string, compat ...apiparity.CompatRule) checkRules {
	t.Helper()
	r, err := buildCheckRules(removed, compat)
	require.NoError(t, err)
	return r
}

var crSrc = scanSource{Workflow: "wf", Scope: "private", File: "prompts/a.md"}

func TestRefFinding_GoldenJSON(t *testing.T) {
	b, err := json.Marshal(refFinding{
		Kind: findingRemovedTool, Workflow: "wf", Scope: "private", File: "prompts/a.md", Line: 3,
		Tool: "instance_subscribe", Token: "instance_subscribe", Confidence: confidenceConfirmed,
	})
	require.NoError(t, err)
	assert.Equal(t,
		`{"kind":"removed_tool","workflow":"wf","scope":"private","file":"prompts/a.md","line":3,"tool":"instance_subscribe","token":"instance_subscribe","confidence":"confirmed"}`,
		string(b), "the finding field names and order are a published contract")
}

func TestScanContent_RemovedToolsBareAndPrefixed(t *testing.T) {
	rules := crRules(t, []string{"instance_subscribe", "system_unsubscribe"})
	got := scanContent(crSrc, "first line\nuse instance_subscribe(x)\n  call mcp__arbitron__system_unsubscribe now\nmcp__other__instance_subscribe", rules)
	assert.Equal(t, []refFinding{
		{Kind: findingRemovedTool, Workflow: "wf", Scope: "private", File: "prompts/a.md", Line: 2, Tool: "instance_subscribe", Token: "instance_subscribe", Confidence: confidenceConfirmed},
		{Kind: findingRemovedTool, Workflow: "wf", Scope: "private", File: "prompts/a.md", Line: 3, Tool: "system_unsubscribe", Token: "system_unsubscribe", Confidence: confidenceConfirmed},
		{Kind: findingRemovedTool, Workflow: "wf", Scope: "private", File: "prompts/a.md", Line: 4, Tool: "instance_subscribe", Token: "instance_subscribe", Confidence: confidenceConfirmed},
	}, got)
}

func TestScanContent_NoSubstringMatches(t *testing.T) {
	rules := crRules(t, []string{"instance_subscribe"},
		apiparity.CompatRule{Tool: "interactive_send_message", Kind: "removed_key", Path: "$.ack"})
	got := scanContent(crSrc, "instance_subscribed\nmyinstance_subscribe\nacknowledged\nback_ack\nsystem_subscribe_x", rules)
	assert.Empty(t, got, "matching is whole-identifier only")
}

func TestScanContent_ObsoleteKeyConfirmedOnlyWhenToolNamedInSameFile(t *testing.T) {
	rules := crRules(t, nil, apiparity.CompatRule{Tool: "interactive_send_message", Kind: "renamed_key", Path: "$.result.legacyAck", Replacement: "turnId"})

	alone := scanContent(crSrc, "read {{legacyAck}}", rules)
	assert.Empty(t, alone, "a key alone cannot consume a tool that is never named in its scan unit")

	named := scanContent(crSrc, "call mcp__arbitron__interactive_send_message\nthen read legacyAck", rules)
	require.Len(t, named, 1)
	assert.Equal(t, 2, named[0].Line)
	assert.Equal(t, confidenceConfirmed, named[0].Confidence)
}

func TestScanContent_ChangedResponseNeedsToolReference(t *testing.T) {
	rules := crRules(t, nil, apiparity.CompatRule{Tool: "interactive_send_message", Kind: "changed_envelope", Path: "$", Note: "202 receipt replaces the synchronous reply"})
	assert.Empty(t, scanContent(crSrc, "send a message and wait", rules))
	got := scanContent(crSrc, "x\nmcp__arbitron__interactive_send_message({...})", rules)
	assert.Equal(t, []refFinding{{Kind: findingChangedResponse, Workflow: "wf", Scope: "private", File: "prompts/a.md", Line: 2, Tool: "interactive_send_message", Token: "interactive_send_message", Confidence: confidenceCandidate}}, got)

	value := crRules(t, nil, apiparity.CompatRule{Tool: "instance_get", Kind: "changed_value", Path: "$.state"})
	got = scanContent(crSrc, "instance_get", value)
	require.Len(t, got, 1)
	assert.Equal(t, findingChangedResponse, got[0].Kind)
}

func TestScanContent_TokenIsOnlyTheMatchedIdentifier(t *testing.T) {
	rules := crRules(t, []string{"instance_subscribe"}, apiparity.CompatRule{Tool: "instance_get", Kind: "removed_key", Path: "$.legacy"})
	content := `{"api_key":"sk-test-SYNTHETIC-0001","tool":"instance_subscribe","reader":"instance_get","legacy":"Bearer sk-test-SYNTHETIC-0001"}`
	got := scanContent(crSrc, content, rules)
	require.Len(t, got, 2)
	b, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "sk-test", "no secret-bearing content in any finding")
	assert.NotContains(t, string(b), "api_key")
	for _, f := range got {
		assert.Contains(t, []string{"instance_subscribe", "legacy"}, f.Token)
	}
}

func TestScanContent_DeduplicatesAndSorts(t *testing.T) {
	rules := crRules(t, []string{"system_subscribe", "instance_subscribe"})
	got := scanContent(crSrc, "system_subscribe system_subscribe instance_subscribe\ninstance_subscribe", rules)
	require.Len(t, got, 3)
	assert.Equal(t, []string{"instance_subscribe", "system_subscribe", "instance_subscribe"}, []string{got[0].Tool, got[1].Tool, got[2].Tool})
	assert.Equal(t, []int{1, 1, 2}, []int{got[0].Line, got[1].Line, got[2].Line})
}

func TestRuleKey(t *testing.T) {
	for path, want := range map[string]string{
		"$.result.accepted": "accepted",
		"data/turnId":       "turnId",
		"$.items[].oldKey":  "oldKey",
		"$.list[0]":         "list",
		"status":            "status",
	} {
		got, err := ruleKey(path)
		require.NoError(t, err, path)
		assert.Equal(t, want, got, path)
	}
	for _, bad := range []string{"", "$", "$.a.b-c", "$.[]"} {
		_, err := ruleKey(bad)
		assert.Error(t, err, "path %q has no scannable key", bad)
	}
}

func TestBuildCheckRules_RejectsUnknownKindAndUnscannableKey(t *testing.T) {
	_, err := buildCheckRules(nil, []apiparity.CompatRule{{Tool: "instance_get", Kind: "moved_somewhere", Path: "$.x"}})
	assert.ErrorContains(t, err, "moved_somewhere")
	_, err = buildCheckRules(nil, []apiparity.CompatRule{{Tool: "instance_get", Kind: "removed_key", Path: "$"}})
	assert.Error(t, err)
	_, err = buildCheckRules([]string{"not a tool"}, nil)
	assert.Error(t, err)
}

func TestLoadCheckRules_UsesTheHistoricalRemovedToolsAndEveryCompatRule(t *testing.T) {
	rules, err := loadCheckRules()
	require.NoError(t, err, "every embedded compatibility rule must load, including unscanned wildcards")
	removed := apiparity.RemovedTools()
	require.Subset(t, removed, []string{"instance_subscribe", "instance_unsubscribe", "system_subscribe", "system_unsubscribe"})
	assert.Equal(t, len(removed), rules.removedCount)
	assert.Len(t, rules.removedTools, len(removed))
	assert.Equal(t, len(apiparity.CompatibilityRules()), rules.compatCount)
	for _, rule := range apiparity.CompatibilityRules() {
		if rule.Tool == "*" {
			assert.Contains(t, []string{"changed_envelope", "changed_value"}, rule.Kind)
			continue // Wildcard reporting is asserted at the command's coverage sink.
		}
		content := rule.Tool
		kind, token := findingChangedResponse, rule.Tool
		if newKey, err := ruleKey(rule.Replacement); err == nil && strings.HasPrefix(rule.Path, "args.") && !rules.currentArgs[rule.Tool][newKey] {
			key, err := ruleKey(rule.Path)
			require.NoError(t, err)
			// The MCP argument kept its name (only REST spells it differently):
			// the rule is loaded but, by itself, never reports a finding.
			only, err := buildCheckRules(nil, []apiparity.CompatRule{rule})
			require.NoError(t, err)
			assert.Empty(t, scanContent(crSrc, content+"\n"+key, only.withCurrentArgs(CommandTable())), "%+v", rule)
			continue
		}
		if rule.Kind == "removed_key" || rule.Kind == "renamed_key" {
			key, err := ruleKey(rule.Path)
			require.NoError(t, err)
			content += "\n" + key
			kind, token = findingObsoleteField, key
		}
		var hit bool
		for _, f := range scanContent(crSrc, content, rules) {
			hit = hit || (f.Kind == kind && f.Tool == rule.Tool && f.Token == token)
		}
		assert.True(t, hit, "embedded rule %+v must be loaded", rule)
	}
	for _, tool := range removed {
		for _, form := range []string{tool, "mcp__arbitron__" + tool} {
			got := scanContent(crSrc, "x "+form+" y", rules)
			var hit bool
			for _, f := range got {
				hit = hit || (f.Kind == findingRemovedTool && f.Tool == tool && f.Token == tool)
			}
			assert.True(t, hit, "%s must be detected from the historical list, active parity row or not", form)
		}
	}
}
