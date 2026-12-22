package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// nonExemptRows is every active parity row compared for equality. CLI-excluded
// rows (DEP-TOKEN-POLICY) are retained MCP tools and are included.
func nonExemptRows() []apiparity.Row {
	var out []apiparity.Row
	for _, row := range apiparity.Rows() {
		if row.Exempt == "" {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tool < out[j].Tool })
	return out
}

// TestParityFixtures: for every non-exempt row, MCP's success JSON equals the
// canonical REST JSON (parsed, not byte-for-byte) and MCP's failure codes equal
// REST's. Mutating cases run on independently seeded stacks (runShapeCase).
// This replaces phase 2's key-difference guard.
func TestParityFixtures(t *testing.T) {
	// The connection cases of Task 4 seed encrypted credentials, which need the
	// master key at boot (setShapeMasterKey: mcp_shapes_providers_test.go).
	setShapeMasterKey(t)
	// The layout_retry cases need the saved revision's arrangement to FAIL
	// (bootQueryStack: one attempt). Under the browser gate (make test-gate)
	// ARBITRON_LAYOUT_BROWSERPATH names a real Chrome, the render succeeds and
	// the revision never becomes retry-eligible, so pin a missing browser here
	// as pinParityWorldEnv does for the other parity worlds.
	setenvForTest(t, "ARBITRON_LAYOUT_BROWSERPATH", filepath.Join(t.TempDir(), "no-such-browser"))
	rows := nonExemptRows()
	require.NotEmpty(t, rows)
	for _, row := range rows {
		row := row
		t.Run(row.Tool, func(t *testing.T) {
			if row.CLIExclusion != "" {
				t.Logf("%s: CLI exclusion %s applies to the arb column only; MCP and REST are still compared", row.Tool, row.CLIExclusion)
			}
			requireShapeCoverage(t, row.Tool)
			for _, c := range shapeCasesFor(row.Tool) {
				c := c
				t.Run(c.Name, func(t *testing.T) { runShapeCase(t, c) })
			}
			if check := shapeDedicatedSuccess[row.Tool]; check != nil {
				// Dedicated checks call t.Setenv, so nothing here runs in parallel.
				t.Run("dedicated-success", check)
			}
		})
	}
}

func TestParityFixtures_NoStaleCases(t *testing.T) {
	active := map[string]bool{}
	for _, row := range nonExemptRows() {
		active[row.Tool] = true
	}
	removed := map[string]bool{}
	for _, tool := range apiparity.RemovedTools() {
		removed[tool] = true
	}
	seen := map[string]bool{}
	for _, c := range shapeCases {
		require.NoError(t, validateShapeCase(c))
		require.False(t, removed[c.Tool], "shape case for removed tool %s", c.Tool)
		require.True(t, active[c.Tool], "shape case %s/%s names no active non-exempt parity row", c.Tool, c.Name)
		key := c.Tool + "/" + c.Name
		require.False(t, seen[key], "duplicate shape case %s", key)
		seen[key] = true
	}
	for tool := range shapeDedicatedSuccess {
		require.False(t, removed[tool], "dedicated success check for removed tool %s", tool)
		require.True(t, active[tool], "dedicated success check for %s names no active non-exempt parity row", tool)
	}
	for tool, reason := range shapeNoFailureCase {
		require.True(t, active[tool], "no-failure reason for unknown tool %s", tool)
		require.NotEmpty(t, strings.TrimSpace(reason), "%s: empty no-failure reason", tool)
	}
}

// requiredCaseMarker names a fixture category design §4.5/§9 demands. Tasks
// 2–6 own the cases; the marker is a case-insensitive substring of the name.
type requiredCaseMarker struct {
	Tool    string
	Marker  string
	Failure bool
}

var requiredCaseMarkers = []requiredCaseMarker{
	{"instance_list", "default window", false},
	{"instance_list", "second page", false},
	{"instance_list", "empty", false},
	{"instance_list", "without submitter identity", false},
	{"instance_list", "undismissed", false},
	{"instance_get", "missing run", true},
	{"trace_get", "without executions", false},
	{"trace_get", "explicit window", false},
	{"variables_history", "explicit window", false},
	{"trace_interventions", "explicit window", false},
	{"workflow_list_files", "library explicit window", false},
	{"instance_trigger", "invalid priority", true},
	{"workflow_list", "explicit window", false},
	{"workflow_set_visibility", "public to department", false},
	{"workflow_list_files", "library both scopes", false},
	{"workflow_read_file", "same-name private and shared", false},
	{"workflow_read_file", "reserved spelling @LIB", true},
	{"workflow_layout_retry", "accepted", false},
	{"workflow_layout_retry", "stale revision", true},
	{"instance_layout_retry", "accepted", false},
	{"instance_layout_retry", "stale revision", true},
	{"interactive_send_message", "run not waiting", true},
	{"connection_get", "credential redaction", false},
	{"connection_list", "explicit pagination", false},
	{"profile_list", "explicit pagination", false},
	{"system_settings_get", "redacted", false},
	{"system_settings_update", "clear webhook", false},
	{"system_update_teams_config", "clear webhook", false},
	{"user_set_role", "forbidden", true},
	{"notification_list", "empty", false},
	{"token_list", "window", false},
}

// requiredDedicatedSuccess lists tools whose success equality is a dedicated
// check (Task 6): the REST side reads what the MCP call created, or the fixture
// cannot be seeded identically on two stacks.
var requiredDedicatedSuccess = []string{"interactive_send_message", "interactive_abandon_session"}

func TestParityFixtures_RequiredCaseMarkers(t *testing.T) {
	for _, m := range requiredCaseMarkers {
		found := false
		for _, c := range shapeCasesFor(m.Tool) {
			if c.Failure == m.Failure && strings.Contains(strings.ToLower(c.Name), strings.ToLower(m.Marker)) {
				found = true
				break
			}
		}
		kind := "success"
		if m.Failure {
			kind = "failure"
		}
		require.True(t, found, "%s: no %s shape case whose name contains %q (design §4.5 category)", m.Tool, kind, m.Marker)
	}
	for _, tool := range requiredDedicatedSuccess {
		require.NotNil(t, shapeDedicatedSuccess[tool], "%s: dedicated success check (Task 6) is not registered", tool)
	}
}

// The embedded rule data check-refs and the release notes read is frozen for
// phase 5. The testdata files are byte copies of the split-point
// adapter/apiparity files (Step 6, `git show "$SPLIT":…`); they are never
// regenerated from the embedded data. Paired review 4 added, by hand and in
// both files, the rules the split-point derivation missed for producers that
// converged afterwards (workflow_audit, workflow_write_file,
// interactive_end_session), authored from the merge-base serializers; see
// adapter/arbcli/checkrefs_converged_rules_test.go.
const frozenCompatGolden, frozenRemovedGolden = "testdata/frozen-compat-rules.json", "testdata/frozen-removed-tools.json"

func TestFrozenCompatibilityRules(t *testing.T) {
	t.Parallel()
	wantCompat, err := os.ReadFile(frozenCompatGolden)
	require.NoError(t, err, "copy the split-point compat_rules.json (Step 6)")
	gotCompat, err := apiparity.FormatCompatRules(apiparity.CompatibilityRules())
	require.NoError(t, err)
	require.Equal(t, string(wantCompat), string(gotCompat), "compat_rules.json is frozen in phase 5")
	frozen, err := apiparity.ParseCompatRules(wantCompat)
	require.NoError(t, err)
	require.NotEmpty(t, frozen)

	rawRemoved, err := os.ReadFile(frozenRemovedGolden)
	require.NoError(t, err, "copy the split-point removed_tools.json (Step 6)")
	var wantRemoved []string
	require.NoError(t, json.Unmarshal(rawRemoved, &wantRemoved))
	require.Equal(t, wantRemoved, apiparity.RemovedTools(), "removed_tools.json is frozen in phase 5")
	require.Equal(t, []string{"instance_subscribe", "instance_unsubscribe", "system_subscribe", "system_unsubscribe"}, wantRemoved)
}
