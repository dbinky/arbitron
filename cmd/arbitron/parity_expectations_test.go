package main

import (
	"fmt"
	"strings"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

type parityAliases struct {
	Values          map[string]string
	Paths, KeyPaths map[string]bool
}

type parityExpectedDifference struct {
	Rule   apiparity.CompatRule
	Source string
}

type parityExpectation struct {
	Status      int
	Code, Reply string
	Raw         *string
	Differences []parityExpectedDifference
}

// parityExpected is authored from the HTTP handlers, not captured responses.
// Status 200 rows below are the explicit WriteJSON(StatusOK) branches in the
// correspondingly named adapter/http handlers. Creation and refusal exceptions
// are enumerated separately; an unknown tool is never assumed successful.
func parityExpected(tool, label string) *parityExpectation {
	statuses := map[int]string{
		200: `connection_update connection_delete connection_get connection_list connection_models instance_get instance_list instance_pause instance_resume instance_cancel instance_retry instance_set_priority instance_layout_retry trace_get trace_get_node trace_interventions variables_get variables_history interactive_send_message interactive_end_session interactive_abandon_session interactive_get_history model_catalog_list model_catalog_refresh model_identity_policy_get model_identity_policy_update profile_update profile_delete profile_get profile_list provider_capabilities notification_list notification_unread_count notification_mark_read notification_dismiss schedule_get schedule_list schedule_update schedule_delete system_config system_settings_get system_settings_update system_update_queue_config system_update_teams_config token_list token_revoke user_list user_set_role workflow_list workflow_get workflow_update workflow_delete workflow_validate workflow_list_files workflow_read_file workflow_write_file workflow_delete_file workflow_publish workflow_set_visibility workflow_unpublish workflow_copy workflow_rename workflow_duplicate workflow_archive workflow_unarchive workflow_transfer_ownership workflow_audit workflow_stats workflow_group_get workflow_group_upsert workflow_group_delete workflow_layout_retry`,
		201: `connection_create profile_create instance_trigger instance_rerun schedule_create token_create workflow_create`,
		202: `schedule_run_now`,
	}
	var status int
	for s, tools := range statuses {
		for _, name := range strings.Fields(tools) {
			if tool == name {
				status = s
			}
		}
	}
	if status == 0 {
		return nil
	}
	e := &parityExpectation{Status: status}
	if label == "retry-success" {
		e.Status = 202
	} // layout handlers persist and acknowledge queued work
	switch label {
	case "not-found":
		e.Status = 404
		e.Code = "NOT_FOUND"
	case "as-user-forbidden":
		e.Status = 403
		e.Code = "FORBIDDEN"
	case "stale-revision", "not-resolution-session":
		e.Status = 409
		e.Code = "CONFLICT"
	case "legacy-no-content":
		e.Status = 204
	}
	if tool == "workflow_read_file" {
		raw := "hello"
		if label == "lib-private" {
			raw = "library text"
		}
		e.Raw = &raw
	}
	if tool == "interactive_send_message" {
		e.Reply = "fixture reply"
	}
	if tool == "instance_list" {
		const source = "adapter/mcp/tools_instance.go:instanceListHandler serializes domain/instance/instance.go:EnrichedInstanceSummary; adapter/apimap/instance.go:EnrichedSummary projects adapter/apidto/instance.go:EnrichedInstanceSummary (optional camelCase fields)"
		for _, pair := range [][2]string{{"RunName", "runName"}, {"FriendlyStep", "friendlyStep"}, {"RetryCount", "retryCount"}, {"NodeType", "nodeType"}} {
			e.Differences = append(e.Differences, parityExpectedDifference{Source: source, Rule: apiparity.CompatRule{Tool: tool, Kind: apiparity.KindRenamedKey, Path: "$[]." + pair[0], Replacement: "$[]." + pair[1]}})
		}
		for _, field := range []string{"Submitter", "Model", "Effort", "Backend", "Provider", "NodeType", "GitRef", "QueuePosition", "FailedNodeID", "ChildCount"} {
			e.Differences = append(e.Differences, parityExpectedDifference{Source: source, Rule: apiparity.CompatRule{Tool: tool, Kind: apiparity.KindRemovedKey, Path: "$[]." + field}})
		}
	}
	return e
}

// normalizeParityValue changes only an exact producer-registered scalar at a
// fixture-declared path. Array order and map cardinality are never discarded.
func normalizeParityValue(v any, path string, aliases parityAliases) (any, []string) {
	var problems []string
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for _, key := range sortedKeys(x) {
			target := key
			if aliases.KeyPaths[path] {
				var ok bool
				target, ok = aliases.Values[key]
				if !ok {
					problems = append(problems, "unregistered generated map key at "+path+"."+key)
					continue
				}
			}
			if _, ok := out[target]; ok {
				problems = append(problems, "alias collision at "+path+"."+target)
				continue
			}
			child, ps := normalizeParityValue(x[key], path+"."+key, aliases)
			problems = append(problems, ps...)
			out[target] = child
		}
		return out, problems
	case []any:
		out := make([]any, len(x))
		for i, child := range x {
			n, ps := normalizeParityValue(child, path+"[]", aliases)
			out[i] = n
			problems = append(problems, ps...)
		}
		return out, problems
	case string:
		if aliases.Paths[path] {
			if alias, ok := aliases.Values[x]; ok {
				return alias, nil
			}
			return x, []string{"unregistered generated scalar at " + path}
		}
	}
	return v, nil
}

func validateExpectedRules(expected []parityExpectedDifference, rules []apiparity.CompatRule) []string {
	var problems []string
	for _, rule := range rules {
		found := false
		for _, entry := range expected {
			if entry.Rule == rule && strings.TrimSpace(entry.Source) != "" {
				found = true
				break
			}
		}
		if !found {
			problems = append(problems, fmt.Sprintf("unexpected difference without source-backed expectation: %+v", rule))
		}
	}
	return problems
}

func validateParityExpected(c parityCase, in caseInput, cp parityCapture) []string {
	e := c.Expected
	if e == nil || e.Status == 0 {
		return []string{"missing explicit status expectation for " + c.Name}
	}
	var problems []string
	if cp.RESTStatus != e.Status {
		problems = append(problems, fmt.Sprintf("REST status %d, expected %d", cp.RESTStatus, e.Status))
	}
	failed := e.Status >= 400
	if cp.MCPError != failed {
		problems = append(problems, "MCP outcome differs from expected status")
	}
	if failed {
		var env struct{ Error, Code string }
		if e.Code == "" {
			problems = append(problems, "missing explicit error code expectation")
		}
		if decodeParityValue(cp.RESTBody, &env) != nil || env.Code != e.Code || env.Error == "" {
			problems = append(problems, "wrong REST error code/envelope")
		}
		return problems
	}
	if cp.Accepted {
		var result struct{ InstanceID, Status, Reply string }
		if e.Reply == "" || decodeParityValue(cp.RESTBody, &result) != nil || result.InstanceID != in.Path["id"] || result.Status != "completed" || result.Reply != e.Reply {
			problems = append(problems, "accepted turn has wrong correlated reply/output")
		}
	}
	if e.Raw != nil {
		if cp.MCPText != *e.Raw {
			problems = append(problems, "MCP raw bytes differ from source")
		}
		if in.Legacy {
			if string(cp.RESTBody) != *e.Raw {
				problems = append(problems, "legacy raw bytes differ from source")
			}
		} else {
			var content struct{ Content string }
			if decodeParityValue(cp.RESTBody, &content) != nil || content.Content != *e.Raw {
				problems = append(problems, "canonical raw-content counterpart differs from source")
			}
		}
	}
	return problems
}
