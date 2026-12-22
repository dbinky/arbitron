package main

import (
	"fmt"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/stretchr/testify/require"
)

func TestDeriveRules_ConditionalRenameRequiresZeroAndOmitEmpty(t *testing.T) {
	t.Parallel()
	rename := apiparity.CompatRule{Tool: "instance_list", Kind: apiparity.KindRenamedKey, Path: "$[].NodeType", Replacement: "$[].nodeType"}
	removed := apiparity.CompatRule{Tool: "instance_list", Kind: apiparity.KindRemovedKey, Path: "$[].NodeType"}
	for _, zero := range []string{`""`, `0`, `false`, `null`, `[]`, `{}`} {
		t.Run(zero, func(t *testing.T) {
			rules, problems := deriveRules("instance_list", caseInput{}, parityCapture{RESTStatus: 200, MCPText: fmt.Sprintf(`[{"NodeType":"webhook_wait"},{"NodeType":%s}]`, zero), RESTBody: []byte(`[{"nodeType":"webhook_wait"},{}]`)})
			require.Empty(t, problems)
			require.Contains(t, rules, rename)
			require.NotContains(t, rules, removed)
			_, problems = mergeRules(rules)
			require.Empty(t, problems)
		})
	}
	for _, nonzero := range []string{`"lost"`, `1`, `true`, `[1]`, `{"v":1}`} {
		rules, problems := deriveRules("instance_list", caseInput{}, parityCapture{RESTStatus: 200, MCPText: fmt.Sprintf(`[{"NodeType":"webhook_wait"},{"NodeType":%s}]`, nonzero), RESTBody: []byte(`[{"nodeType":"webhook_wait"},{}]`)})
		require.Empty(t, problems)
		require.Contains(t, rules, removed)
		_, problems = mergeRules(rules)
		require.Contains(t, problems, "instance_list $[].NodeType is both removed and renamed")
	}
	// A similarly shaped field without the canonical DTO omitempty contract is
	// still a contradiction, even if the missing value happens to be zero.
	rules, problems := deriveRules("instance_list", caseInput{}, parityCapture{RESTStatus: 200, MCPText: `[{"RunName":"run"},{"RunName":""}]`, RESTBody: []byte(`[{"runName":"run"},{}]`)})
	require.Empty(t, problems)
	_, problems = mergeRules(rules)
	require.Contains(t, problems, "instance_list $[].RunName is both removed and renamed")
}
