package main

import (
	"encoding/json"
	"strings"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// The allowlist is the omitempty contract in adapter/apidto/instance.go, not
// a spelling heuristic. Required fields (e.g. RunName) never qualify.
func optionalParityRename(tool, path, replacement string) bool {
	fields := ""
	prefix := "$[]."
	switch tool {
	case "instance_list":
		fields = "FriendlyStep Model Effort Backend Provider NodeType GitRef QueuePosition FailedNodeID ChildCount"
	case "trace_get", "trace_get_node":
		fields = "ResolvedInputs Output Error LLMConversation LLMModel LLMTokensIn LLMTokensOut ScriptStdout ScriptStderr ScriptExitCode CompletedAt"
		if tool == "trace_get_node" {
			prefix = "$."
		}
	}
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	for _, field := range strings.Fields(fields) {
		if path == prefix+field && canonKey(strings.TrimPrefix(replacement, prefix)) == canonKey(field) {
			return true
		}
	}
	return false
}

func jsonZero(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case bool:
		return !x
	case json.Number:
		// JSON numeric zero includes exponent and negative-zero spellings.
		for _, c := range strings.Split(strings.ToLower(string(x)), "e")[0] {
			if c != '0' && c != '.' && c != '-' {
				return false
			}
		}
		return true
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

func resolveConditionalRenames(rules []apiparity.CompatRule, omissions map[string][]any) []apiparity.CompatRule {
	renames := map[string]string{}
	for _, r := range rules {
		if r.Kind == apiparity.KindRenamedKey {
			renames[r.Tool+" "+r.Path] = r.Replacement
		}
	}
	out := make([]apiparity.CompatRule, 0, len(rules))
	for _, r := range rules {
		key := r.Tool + " " + r.Path
		values := omissions[key]
		conditional := r.Kind == apiparity.KindRemovedKey && len(values) > 0 && optionalParityRename(r.Tool, r.Path, renames[key])
		for _, v := range values {
			conditional = conditional && jsonZero(v)
		}
		if !conditional {
			out = append(out, r)
		}
	}
	return out
}
