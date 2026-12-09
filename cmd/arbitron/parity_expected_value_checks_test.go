package main

import (
	"fmt"
	"reflect"
	"strings"
)

// The source-backed changed-value entries describe specific projections, not
// permission for arbitrary drift at those paths. Pin their actual fixture
// values before the mechanical diff (and before the update-file branch).
func validateParityChangedValues(c parityCase, cp parityCapture) []string {
	label := strings.TrimPrefix(c.Name, c.Tool+"/")
	switch c.Tool {
	case "instance_set_priority", "notification_mark_read", "connection_get", "connection_list", "model_catalog_list", "model_catalog_refresh":
	default:
		return nil
	}
	var problems []string
	field := func(doc map[string]any, key string, want any) {
		got, ok := doc[key]
		if !ok || !reflect.DeepEqual(got, want) {
			problems = append(problems, fmt.Sprintf("%s: source-authored value differs at %s", c.Name, key))
		}
	}
	var m, r any
	if decodeParityValue([]byte(cp.MCPText), &m) != nil || decodeParityValue(cp.RESTBody, &r) != nil {
		return []string{c.Name + ": expected JSON for source-authored values"}
	}
	if c.Tool == "connection_list" {
		if label != "defaults" {
			return nil
		}
		for i, doc := range []any{m, r} {
			rows, ok := doc.([]any)
			if !ok {
				return []string{c.Name + ": expected connection array"}
			}
			found := false
			for _, row := range rows {
				obj, ok := row.(map[string]any)
				if !ok {
					return []string{c.Name + ": expected connection object"}
				}
				if obj["name"] == "fx-cred" {
					found = true
					if i == 0 {
						field(obj, "base_url", parityCredURL)
					} else {
						field(obj, "baseUrl", "https://example.invalid/x")
					}
				}
			}
			if !found {
				problems = append(problems, c.Name+": credentialed source connection missing")
			}
		}
		return problems
	}
	mo, mok := m.(map[string]any)
	ro, rok := r.(map[string]any)
	if !mok || !rok {
		return []string{c.Name + ": expected response objects"}
	}
	switch c.Tool {
	case "instance_set_priority":
		// tools_instance.go:instanceSetPriorityHandler; InstanceHandler.SetPriority.
		field(mo, "status", "updated")
		field(ro, "status", "priority_updated")
	case "notification_mark_read":
		// tools_system.go:notificationMarkReadHandler; NotificationHandler.MarkRead.
		field(mo, "status", "all marked read")
		field(ro, "status", "ok")
	case "connection_get":
		// tools_connection.go:metaOf keeps userinfo; apimap.Connection strips it.
		if label == "redacted-credentials" {
			field(mo, "base_url", parityCredURL)
			field(ro, "baseUrl", "https://example.invalid/x")
		}
	case "model_catalog_refresh":
		// ProjectCatalog/PublicRefreshReport retain nil Changes; RefreshReport allocates [].
		field(mo, "changes", nil)
		field(ro, "changes", []any{})
	case "model_catalog_list":
		// The offline boot report has no entries, unmatched targets or advances.
		var mEntries any
		if label == "window" {
			mEntries = []any{}
		}
		field(mo, "entries", mEntries)
		field(ro, "entries", []any{})
		field(mo, "unmatched_targets", nil)
		field(ro, "unmatchedTargets", []any{})
		for i, doc := range []map[string]any{mo, ro} {
			rows, ok := doc["reports"].([]any)
			if !ok || len(rows) == 0 {
				problems = append(problems, c.Name+": offline boot refresh report missing")
				continue
			}
			for _, row := range rows {
				obj, ok := row.(map[string]any)
				if !ok {
					problems = append(problems, c.Name+": invalid refresh report")
					continue
				}
				var want any
				if i == 1 {
					want = []any{}
				}
				field(obj, "changes", want)
			}
		}
	}
	return problems
}
