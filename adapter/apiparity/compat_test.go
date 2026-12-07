package apiparity_test

import (
	"os"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompatibilityRules_EmbeddedFileIsCanonical(t *testing.T) {
	raw, err := os.ReadFile("compat_rules.json")
	require.NoError(t, err)
	parsed, err := apiparity.ParseCompatRules(raw)
	require.NoError(t, err)
	assert.Equal(t, parsed, apiparity.CompatibilityRules(), "the embedded bytes are the file on disk")
	formatted, err := apiparity.FormatCompatRules(parsed)
	require.NoError(t, err)
	assert.Equal(t, string(raw), string(formatted), "compat_rules.json is in canonical form (frozen since phase 5; see cmd/arbitron/testdata/frozen-compat-rules.json)")
}

func TestCompatibilityRules_ToolsAreRetainedRowsOrAllTools(t *testing.T) {
	for _, r := range apiparity.CompatibilityRules() {
		if r.Tool == apiparity.AllTools {
			continue
		}
		row, ok := apiparity.Lookup(r.Tool)
		require.True(t, ok, "rule for unknown tool %s", r.Tool)
		assert.Empty(t, row.Exempt, "rule for exempt tool %s", r.Tool)
	}
}

func TestFormatCompatRules_SortsAndRoundTrips(t *testing.T) {
	rules := []apiparity.CompatRule{
		{Tool: "workflow_get", Kind: apiparity.KindRemovedKey, Path: "$.b"},
		{Tool: "instance_get", Kind: apiparity.KindRenamedKey, Path: "$.WorkflowName", Replacement: "$.workflowName"},
		{Tool: apiparity.AllTools, Kind: apiparity.KindChangedEnvelope, Path: "$", Note: "errors"},
		{Tool: "workflow_get", Kind: apiparity.KindChangedValue, Path: "$.a"},
	}
	out, err := apiparity.FormatCompatRules(rules)
	require.NoError(t, err)
	assert.Equal(t, `[
  {
    "tool": "*",
    "kind": "changed_envelope",
    "path": "$",
    "note": "errors"
  },
  {
    "tool": "instance_get",
    "kind": "renamed_key",
    "path": "$.WorkflowName",
    "replacement": "$.workflowName"
  },
  {
    "tool": "workflow_get",
    "kind": "changed_value",
    "path": "$.a"
  },
  {
    "tool": "workflow_get",
    "kind": "removed_key",
    "path": "$.b"
  }
]
`, string(out))
	back, err := apiparity.ParseCompatRules(out)
	require.NoError(t, err)
	assert.Len(t, back, 4)
	assert.Equal(t, "*", back[0].Tool)

	empty, err := apiparity.FormatCompatRules(nil)
	require.NoError(t, err)
	assert.Equal(t, "[]\n", string(empty))
	assert.Equal(t, "workflow_get", rules[0].Tool, "formatting must not sort the caller's slice")
	assert.Equal(t, "$.b", rules[0].Path)
	_, err = apiparity.FormatCompatRules([]apiparity.CompatRule{{Tool: "a", Kind: "unknown", Path: "$"}})
	assert.Error(t, err)
}

func TestParseCompatRules_RejectsInvalidRules(t *testing.T) {
	cases := map[string]string{
		"not an array":           `{}`,
		"null is not an array":   `null`,
		"null rule":              `[null]`,
		"empty key segment":      `[{"tool":"a","kind":"removed_key","path":"$.a..b"}]`,
		"trailing separator":     `[{"tool":"a","kind":"removed_key","path":"$.a."}]`,
		"invalid array suffix":   `[{"tool":"a","kind":"removed_key","path":"$[]x"}]`,
		"invalid array index":    `[{"tool":"a","kind":"removed_key","path":"$.a[0]"}]`,
		"empty argument segment": `[{"tool":"a","kind":"removed_key","path":"args..x"}]`,
		"malformed JSON":         `[`,
		"unknown field":          `[{"tool":"a","kind":"removed_key","path":"$.x","extra":1}]`,
		"missing tool":           `[{"kind":"removed_key","path":"$.x"}]`,
		"unknown kind":           `[{"tool":"a","kind":"moved","path":"$.x"}]`,
		"bad path":               `[{"tool":"a","kind":"removed_key","path":"x"}]`,
		"rename without target":  `[{"tool":"a","kind":"renamed_key","path":"$.X"}]`,
		"bad replacement":        `[{"tool":"a","kind":"renamed_key","path":"$.X","replacement":"x"}]`,
		"replacement on removal": `[{"tool":"a","kind":"removed_key","path":"$.X","replacement":"$.x"}]`,
		"all-tools non-envelope": `[{"tool":"*","kind":"removed_key","path":"$.x"}]`,
		"duplicate":              `[{"tool":"a","kind":"removed_key","path":"$.x"},{"tool":"a","kind":"removed_key","path":"$.x"}]`,
		"unsorted":               `[{"tool":"b","kind":"removed_key","path":"$.x"},{"tool":"a","kind":"removed_key","path":"$.x"}]`,
		"trailing data":          `[] []`,
	}
	for name, raw := range cases {
		_, err := apiparity.ParseCompatRules([]byte(raw))
		assert.Error(t, err, name)
	}
	ok, err := apiparity.ParseCompatRules([]byte(`[{"tool":"a","kind":"changed_value","path":"$[].x"},{"tool":"a","kind":"removed_key","path":"args.y"}]`))
	require.NoError(t, err)
	assert.Len(t, ok, 2)
}

func TestRemovedTools_ReturnsCopy(t *testing.T) {
	got := apiparity.RemovedTools()
	got[0] = "mutated"
	assert.Equal(t, "instance_subscribe", apiparity.RemovedTools()[0])
}
