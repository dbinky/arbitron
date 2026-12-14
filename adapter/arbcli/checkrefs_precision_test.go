package arbcli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// A key that is still a current argument of the rule's tool is how every
// caller of that tool spells its input, so naming the tool in the same file
// cannot confirm the key as an obsolete response read. It stays a candidate,
// which the operator can triage with --dispositions.
func TestScanContent_CurrentArgumentOfTheToolIsNeverConfirmed(t *testing.T) {
	rules := crRules(t, nil, apiparity.CompatRule{Tool: "instance_retry", Kind: "removed_key", Path: "$.id"})
	rules = rules.withCurrentArgs([]Command{{Path: []string{"instance", "retry"}, Tool: "instance_retry", Args: []Arg{{Name: "id"}, {Name: "variables"}}}})

	got := scanContent(crSrc, "# the orchestrator calls instance_retry\njq .id row.json", rules)
	require.Len(t, got, 1)
	assert.Equal(t, findingObsoleteField, got[0].Kind)
	assert.Equal(t, 2, got[0].Line)
	assert.Equal(t, "id", got[0].Token)
	assert.Equal(t, confidenceCandidate, got[0].Confidence, "id is instance_retry's own argument; co-occurrence cannot confirm it")
}

func TestScanContent_ArgumentOfAnotherToolDoesNotDowngrade(t *testing.T) {
	rules := crRules(t, nil, apiparity.CompatRule{Tool: "instance_trigger", Kind: "removed_key", Path: "$.queued"})
	rules = rules.withCurrentArgs([]Command{{Path: []string{"instance", "list"}, Tool: "instance_list", Args: []Arg{{Name: "queued"}}}})

	got := scanContent(crSrc, "call instance_trigger then read .queued", rules)
	require.Len(t, got, 1)
	assert.Equal(t, confidenceConfirmed, got[0].Confidence, "only the rule's own tool's arguments downgrade")
}

// An args.* compatibility rule records an MCP argument whose REST body name
// differs. When the MCP argument still has the old name, passing it is
// correct and is not a finding.
func TestScanContent_RequestRuleForAnUnchangedArgumentIsNotAFinding(t *testing.T) {
	rules := crRules(t, nil, apiparity.CompatRule{Tool: "profile_create", Kind: "renamed_key", Path: "args.connection_ref", Replacement: "args.connectionRef"})
	rules = rules.withCurrentArgs([]Command{{Path: []string{"profile", "create"}, Tool: "profile_create", Args: []Arg{{Name: "connection_ref"}}}})
	got := scanContent(crSrc, "call mcp__arbitron__profile_create with connection_ref: lunaroute", rules)
	assert.Empty(t, got)
}

// When the MCP argument really was renamed (the old name is no longer an
// argument), a manifest still passing it is broken and is confirmed.
func TestScanContent_RequestRuleForARenamedArgumentIsConfirmed(t *testing.T) {
	rules := crRules(t, nil, apiparity.CompatRule{Tool: "system_settings_update", Kind: "renamed_key", Path: "args.catalog_url", Replacement: "args.catalogUrl"})
	rules = rules.withCurrentArgs([]Command{{Path: []string{"system", "settings", "update"}, Tool: "system_settings_update", Args: []Arg{{Name: "catalogUrl"}}}})
	got := scanContent(crSrc, "call system_settings_update with catalog_url: x", rules)
	require.Len(t, got, 1)
	assert.Equal(t, "catalog_url", got[0].Token)
	assert.Equal(t, confidenceConfirmed, got[0].Confidence)
}

func TestLoadCheckRules_CurrentArgumentsComeFromTheCommandTable(t *testing.T) {
	rules, err := loadCheckRules()
	require.NoError(t, err)
	assert.True(t, rules.currentArgs["instance_retry"]["id"])
	assert.True(t, rules.currentArgs["profile_create"]["context_window"])
	assert.False(t, rules.currentArgs["instance_get"]["context_window"])

	got := scanContent(crSrc, "MCP profile_create\ncontext_window: 1m", rules)
	for _, f := range got {
		assert.NotEqual(t, confidenceConfirmed, f.Confidence, "%+v: context_window is profile_create's current argument", f)
	}
}

func TestLoadCheckRules_RealRequestRules(t *testing.T) {
	rules, err := loadCheckRules()
	require.NoError(t, err)
	quiet := scanContent(crSrc, "connection_update api_key\nmodel_identity_policy_update expected_revision", rules)
	assert.Empty(t, quiet, "these MCP arguments are unchanged; only their REST names differ")

	// connection_ref and version_groups are also renamed response keys of
	// their tools, so they stay visible, but only as triageable candidates.
	for _, f := range scanContent(crSrc, "profile_create connection_ref\nmodel_identity_policy_update rules version_groups", rules) {
		assert.Equal(t, confidenceCandidate, f.Confidence, "%+v", f)
	}

	got := scanContent(crSrc, "system_settings_update teams_webhook_url", rules)
	require.NotEmpty(t, got)
	assert.Equal(t, confidenceConfirmed, got[0].Confidence, "system_settings_update renamed this MCP argument")
}
