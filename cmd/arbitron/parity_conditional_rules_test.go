package main

import (
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Owner decision DEP-CONDITIONAL-RENAME resolves this real mixed-row conflict
// only because omitted NodeType values are zero and the REST DTO is omitempty.
func TestParityFixtures_ConditionalKeyRulesConflict(t *testing.T) {
	pinParityWorldEnv(t)
	c := parityFixtureNamed(t, "instance_list/defaults")
	w := bootParityWorld(t)
	in, cp := runParityCase(t, c, w, w)
	require.Empty(t, validateParityExpected(c, in, cp))
	var mcp, rest []map[string]any
	require.NoError(t, decodeParityValue([]byte(cp.MCPText), &mcp))
	require.NoError(t, decodeParityValue(cp.RESTBody, &rest))
	require.Len(t, mcp, 2)
	require.Len(t, rest, 2)
	byID := map[string]map[string]any{}
	for _, row := range rest {
		byID[row["id"].(string)] = row
	}
	states := map[string]bool{}
	for _, row := range mcp {
		// domain/instance.EnrichedInstanceSummary emits NodeType even when empty.
		// apimap.EnrichedSummary copies it to apidto's omitempty nodeType field.
		state := row["state"].(string)
		states[state] = true
		target, ok := byID[row["id"].(string)]
		require.True(t, ok)
		switch state {
		case "waiting":
			assert.Equal(t, "webhook_wait", row["NodeType"])
			assert.Equal(t, "webhook_wait", target["nodeType"])
		case "completed":
			assert.Equal(t, "", row["NodeType"])
			_, exists := target["nodeType"]
			assert.False(t, exists)
		default:
			t.Fatalf("unexpected fixture state %s", state)
		}
	}
	assert.Equal(t, map[string]bool{"waiting": true, "completed": true}, states)
	rules, problems := deriveRules(c.Tool, in, cp)
	require.Empty(t, problems)
	assert.Contains(t, rules, apiparity.CompatRule{Tool: "instance_list", Kind: apiparity.KindRenamedKey, Path: "$[].NodeType", Replacement: "$[].nodeType"})
	assert.NotContains(t, rules, apiparity.CompatRule{Tool: "instance_list", Kind: apiparity.KindRemovedKey, Path: "$[].NodeType"})
	_, problems = mergeRules(rules)
	assert.Empty(t, problems)
}
