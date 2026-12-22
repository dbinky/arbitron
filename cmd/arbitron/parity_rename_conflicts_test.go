package main

import (
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/stretchr/testify/require"
)

func TestDeriveRules_RenameTargetsConflictWithinArray(t *testing.T) {
	t.Parallel()
	rules, problems := deriveRules("instance_list", caseInput{}, parityCapture{RESTStatus: 200, MCPText: `[{"NodeType":"a"},{"NodeType":"b"}]`, RESTBody: []byte(`[{"nodeType":"a"},{"node_type":"b"}]`)})
	require.Empty(t, problems)
	require.Len(t, rules, 2, "deduplication must retain conflicting replacement evidence")
	_, problems = mergeRules(rules)
	require.Contains(t, problems, "instance_list $[].NodeType renamed to both $[].nodeType and $[].node_type")
}

func TestConditionalRename_AllFixturesMustHaveZeroOmissions(t *testing.T) {
	t.Parallel()
	rename := apiparity.CompatRule{Tool: "instance_list", Kind: apiparity.KindRenamedKey, Path: "$[].NodeType", Replacement: "$[].nodeType"}
	removed := apiparity.CompatRule{Tool: "instance_list", Kind: apiparity.KindRemovedKey, Path: "$[].NodeType"}
	rules := []apiparity.CompatRule{rename, removed}
	key := "instance_list $[].NodeType"
	require.Equal(t, []apiparity.CompatRule{rename}, resolveConditionalRenames(rules, map[string][]any{key: {"", nil}}))
	require.Equal(t, rules, resolveConditionalRenames(rules, map[string][]any{key: {"", "lost"}}))
	require.Equal(t, rules, resolveConditionalRenames(rules, nil), "a missing producer must not bless an omission")
}
