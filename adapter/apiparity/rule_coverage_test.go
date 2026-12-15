package apiparity_test

import (
	"regexp"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// reviewedUnchanged lists every retained, non-exempt MCP tool that has no
// compatibility rule because its response and arguments were reviewed against
// the merge-base (22709990) serializer and found unchanged relative to
// canonical REST (paired:4, independent approval of 6db576b3). Each entry
// cites that merge-base handler as file:function. A tool whose shape changes
// must gain a rule in compat_rules.json and leave this list.
var reviewedUnchanged = map[string]string{
	"connection_delete":           "adapter/mcp/tools_connection.go:connectionDeleteHandler",
	"instance_layout_retry":       "adapter/mcp/tools_layout.go:instanceLayoutRetryHandler",
	"interactive_abandon_session": "adapter/mcp/tools_interactive.go:interactiveAbandonSessionHandler",
	"profile_delete":              "adapter/mcp/tools_profile.go:profileDeleteHandler",
	"schedule_create":             "adapter/mcp/tools_schedule.go:scheduleCreateHandler",
	"schedule_delete":             "adapter/mcp/tools_schedule.go:scheduleDeleteHandler",
	"schedule_get":                "adapter/mcp/tools_schedule.go:scheduleGetHandler",
	"schedule_list":               "adapter/mcp/tools_schedule.go:scheduleListHandler",
	"schedule_run_now":            "adapter/mcp/tools_schedule.go:scheduleRunNowHandler",
	"schedule_update":             "adapter/mcp/tools_schedule.go:scheduleUpdateHandler",
	"system_config":               "adapter/mcp/tools_system.go:systemConfigHandler",
	"token_create":                "adapter/mcp/tools_token.go:tokenCreateHandler",
	"token_list":                  "adapter/mcp/tools_token.go:tokenListHandler",
	"token_revoke":                "adapter/mcp/tools_token.go:tokenRevokeHandler",
	"user_list":                   "adapter/mcp/tools_user.go:userListHandler",
	"variables_get":               "adapter/mcp/tools_trace.go:variablesGetHandler",
	"workflow_archive":            "adapter/mcp/tools_workflow.go:workflowArchiveHandler",
	"workflow_copy":               "adapter/mcp/tools_workflow.go:workflowCopyHandler",
	"workflow_delete":             "adapter/mcp/tools_workflow.go:workflowDeleteHandler",
	"workflow_delete_file":        "adapter/mcp/tools_workflow.go:workflowDeleteFileHandler",
	"workflow_duplicate":          "adapter/mcp/tools_workflow.go:workflowDuplicateHandler",
	"workflow_get":                "adapter/mcp/tools_workflow.go:workflowGetHandler",
	"workflow_group_delete":       "adapter/mcp/tools_workflow_group.go:workflowGroupDeleteHandler",
	"workflow_group_get":          "adapter/mcp/tools_workflow_group.go:workflowGroupGetHandler",
	"workflow_group_upsert":       "adapter/mcp/tools_workflow_group.go:workflowGroupUpsertHandler",
	"workflow_layout_retry":       "adapter/mcp/tools_layout.go:workflowLayoutRetryHandler",
	"workflow_list":               "adapter/mcp/tools_workflow.go:workflowListHandler",
	"workflow_list_files":         "adapter/mcp/tools_workflow.go:workflowListFilesHandler",
	"workflow_publish":            "adapter/mcp/tools_workflow.go:workflowPublishHandler",
	"workflow_rename":             "adapter/mcp/tools_workflow.go:workflowRenameHandler",
	"workflow_set_visibility":     "adapter/mcp/tools_workflow.go:workflowSetVisibilityHandler",
	"workflow_stats":              "adapter/mcp/tools_system.go:workflowStatsHandler",
	"workflow_transfer_ownership": "adapter/mcp/tools_workflow.go:workflowTransferOwnershipHandler",
	"workflow_unarchive":          "adapter/mcp/tools_workflow.go:workflowUnarchiveHandler",
	"workflow_unpublish":          "adapter/mcp/tools_workflow.go:workflowUnpublishHandler",
	"workflow_validate":           "adapter/mcp/tools_workflow.go:workflowValidateHandler",
	"system_settings_get":         "adapter/mcp/tools_system.go:systemSettingsHandler",
	// Remote-runner tools (the remote-runners epic): new since the converged
	// serializers, never on main or prod, so no workflow references an older
	// shape; their errors are covered by the envelope rule.
	"runner_cordon":       "adapter/mcp/tools_runner.go:runnerCordonHandler",
	"runner_drain":        "adapter/mcp/tools_runner.go:runnerDrainHandler",
	"runner_events":       "adapter/mcp/tools_runner.go:runnerEventsHandler",
	"runner_get":          "adapter/mcp/tools_runner.go:runnerGetHandler",
	"runner_key_create":   "adapter/mcp/tools_runner_key.go:runnerKeyCreateHandler",
	"runner_key_list":     "adapter/mcp/tools_runner_key.go:runnerKeyListHandler",
	"runner_key_revoke":   "adapter/mcp/tools_runner_key.go:runnerKeyRevokeHandler",
	"runner_list":         "adapter/mcp/tools_runner.go:runnerListHandler",
	"runner_source_probe": "adapter/mcp/tools_runner.go:runnerProbeHandler",
	"runner_uncordon":     "adapter/mcp/tools_runner.go:runnerCordonHandler",
	"runner_update":       "adapter/mcp/tools_runner.go:runnerUpdateHandler",
}

// uncoveredTools returns, sorted, the non-exempt row tools with neither a
// tool-specific compatibility rule nor a reviewed-unchanged entry, and the
// reviewed entries that are stale (no such retained row, an exempt row, or a
// tool that now has a rule).
func uncoveredTools(rows []apiparity.Row, rules []apiparity.CompatRule, reviewed map[string]string) (missing, stale []string) {
	ruled := map[string]bool{}
	for _, r := range rules {
		if r.Tool != apiparity.AllTools { // the wildcard envelope rule covers no tool's shape
			ruled[r.Tool] = true
		}
	}
	retained := map[string]bool{}
	for _, row := range rows {
		if row.Exempt != "" {
			continue
		}
		retained[row.Tool] = true
		if !ruled[row.Tool] && reviewed[row.Tool] == "" {
			missing = append(missing, row.Tool)
		}
	}
	for tool := range reviewed {
		if !retained[tool] || ruled[tool] {
			stale = append(stale, tool)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	return missing, stale
}

// G-42: rule coverage of converged MCP producers is structural. Every retained
// tool either has a compatibility rule or is explicitly reviewed unchanged.
func TestCompatRuleCoverage_EveryRetainedToolHasARuleOrReviewedEntry(t *testing.T) {
	missing, stale := uncoveredTools(apiparity.Rows(), apiparity.CompatibilityRules(), reviewedUnchanged)
	assert.Empty(t, missing, "tools with neither a compat rule nor a reviewed-unchanged entry citing their merge-base serializer")
	assert.Empty(t, stale, "reviewed-unchanged entries for tools that are gone, exempt or now have rules")
	citation := regexp.MustCompile(`^adapter/mcp/[a-z_]+\.go:[A-Za-z]+$`)
	for tool, cite := range reviewedUnchanged {
		assert.Regexp(t, citation, cite, "%s must cite its merge-base serializer as file:function", tool)
	}
}

func TestCompatRuleCoverage_GuardGoesRedForAnUncoveredTool(t *testing.T) {
	rows := []apiparity.Row{
		{Tool: "a_ruled", REST: []apiparity.Binding{{Method: "GET", Path: "/a"}}},
		{Tool: "b_reviewed", REST: []apiparity.Binding{{Method: "GET", Path: "/b"}}},
		{Tool: "c_neither", REST: []apiparity.Binding{{Method: "GET", Path: "/c"}}},
		{Tool: "d_wildcard_only", REST: []apiparity.Binding{{Method: "GET", Path: "/d"}}},
		{Tool: "e_exempt", Exempt: "stdio only"},
	}
	rules := []apiparity.CompatRule{
		{Tool: apiparity.AllTools, Kind: apiparity.KindChangedEnvelope, Path: "$"},
		{Tool: "a_ruled", Kind: apiparity.KindRemovedKey, Path: "$.x"},
	}
	reviewed := map[string]string{"b_reviewed": "adapter/mcp/tools_b.go:bHandler", "a_ruled": "x", "gone": "x", "e_exempt": "x"}
	missing, stale := uncoveredTools(rows, rules, reviewed)
	assert.Equal(t, []string{"c_neither", "d_wildcard_only"}, missing)
	assert.Equal(t, []string{"a_ruled", "e_exempt", "gone"}, stale)
}
