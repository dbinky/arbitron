package mcp

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// legacyFreeTextErrorFiles lists the tool files that still build free-text
// tool errors. Phase 5 tasks 2–7 convert them to ToolError/ToolErrorCode and
// delete their entries; the list must be empty after Task 7.
var legacyFreeTextErrorFiles = map[string]bool{
	"tools_connection.go":            true, // Task 4
	"tools_connection_models.go":     true, // Task 4
	"tools_instance.go":              true, // Task 2
	"tools_interactive.go":           true, // Task 6
	"tools_layout.go":                true, // Task 3
	"tools_library.go":               true, // Task 3
	"tools_model_catalog.go":         true, // Task 4
	"tools_model_identity_policy.go": true, // Task 4
	"tools_profile.go":               true, // Task 4
	"tools_schedule.go":              true, // Task 5
	"tools_streaming.go":             true, // Task 7 (deleted)
	"tools_system.go":                true, // Task 5
	"tools_token.go":                 true, // Task 5
	"tools_trace.go":                 true, // Task 2
	"tools_user.go":                  true, // Task 5
	"tools_workflow.go":              true, // Task 3
	"tools_workflow_group.go":        true, // Task 3
	"window.go":                      true, // Task 7 (windowFromArgs, unused after Tasks 3–5)
}

func productionSources(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	out := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		out[name] = string(src)
	}
	return out
}

func TestNoFreeTextToolErrors(t *testing.T) {
	sources := productionSources(t)
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if name == "errors.go" {
			continue // the single place allowed to construct the MCP error result
		}
		uses := strings.Contains(sources[name], "NewToolResultError")
		if legacyFreeTextErrorFiles[name] {
			if !uses {
				t.Errorf("%s no longer builds free-text tool errors: delete it from legacyFreeTextErrorFiles", name)
			}
			continue
		}
		if uses {
			t.Errorf("%s builds a free-text tool error; return ToolError(err) or ToolErrorCode(code, message)", name)
		}
	}
	for name := range legacyFreeTextErrorFiles {
		if _, ok := sources[name]; !ok {
			t.Errorf("%s is listed in legacyFreeTextErrorFiles but does not exist", name)
		}
	}
}

// rawErrorInCodedMessage matches ToolErrorCode calls that forward an error's
// text; service errors must go through ToolError so 5xx detail is sanitized.
var rawErrorInCodedMessage = regexp.MustCompile(`ToolErrorCode\([^\n]*\b[a-zA-Z]*[eE]rr\.Error\(\)`)

func TestToolErrorCodeNeverForwardsRawErrors(t *testing.T) {
	for name, src := range productionSources(t) {
		for i, line := range strings.Split(src, "\n") {
			if rawErrorInCodedMessage.MatchString(line) {
				t.Errorf("%s:%d forwards an error's text through ToolErrorCode; use ToolError(err): %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}
}
