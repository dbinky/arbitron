package arbgen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func testTable() Table {
	return Table{
		Workflows: []string{"WF"},
		Roles:     map[string]string{"LIVE-doer": "coder"},
		RoleFamilies: map[string]RoleFamily{
			"coder": {Family: "claude", Model: "claude-sonnet-5-6", Kind: "agent", Backend: "claude-code"},
		},
		Literals: map[string][]LiteralEntry{
			"WF": {
				{Node: "setup", Pointer: "/config/operations/0/value", Live: "deepseek", Action: "map", Role: "coder"},
				{Node: "judge", Pointer: "/config/args/1", Live: "gpt", Action: "keep", Reason: "the judge role is GPT"},
			},
		},
		Routes: map[string][]RouteEntry{},
		Descriptions: map[string]DescriptionEntry{
			"WF": {Live: "live description", Bundled: "bundled description"},
		},
		Labels: map[string][]LabelEntry{},
	}
}

func TestGenerateRewritesLiteralsAndKeepsListedLiteral(t *testing.T) {
	export := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "setup", "type": "transform", "config": {"operations": [{"variable": "doer_family", "operation": "set", "value": "deepseek"}]}, "label": "run"},
    {"id": "agent", "type": "agent_call", "config": {"model_profile": "LIVE-doer", "templateFile": "@lib/arb/prompt.md"}, "label": "agent"},
    {"id": "judge", "type": "script", "config": {"scriptFile": "@lib/arb/a.sh", "args": ["--judge-family", "gpt"]}, "label": "judge"}
  ],
  "edges": []
}`)
	writeFile(t, filepath.Join(export, "WF", "prompt.md"), "{{include:@lib/arb/preamble.md}}\n")
	writeFile(t, filepath.Join(lib, "a.sh"), `. "$HERE/b.sh"
sh "$HERE/c.sh"
`)
	writeFile(t, filepath.Join(lib, "b.sh"), "b\n")
	writeFile(t, filepath.Join(lib, "c.sh"), "c\n")
	writeFile(t, filepath.Join(lib, "preamble.md"), "preamble\n")
	writeFile(t, filepath.Join(lib, "prompt.md"), "prompt\n")

	files, err := Generate(export, lib, testTable())
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if files == nil {
		t.Fatal("Generate returned nil map")
	}

	var wf struct {
		Description string `json:"description"`
		Nodes       []struct {
			ID     string `json:"id"`
			Config struct {
				ModelProfile string `json:"model_profile"`
				Args         []string
				Operations   []struct {
					Variable string `json:"variable"`
					Value    string `json:"value"`
				} `json:"operations"`
			} `json:"config"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(files["WF/workflow.json"], &wf); err != nil {
		t.Fatal(err)
	}
	if wf.Description != "bundled description" {
		t.Errorf("description = %q, want bundled description", wf.Description)
	}
	byID := map[string]int{}
	for i, n := range wf.Nodes {
		byID[n.ID] = i
	}
	if got := wf.Nodes[byID["setup"]].Config.Operations[0].Value; got != "claude" {
		t.Errorf("setup doer_family literal = %q, want claude", got)
	}
	if got := wf.Nodes[byID["judge"]].Config.Args[1]; got != "gpt" {
		t.Errorf("kept judge literal = %q, want gpt", got)
	}
	if got := wf.Nodes[byID["agent"]].Config.ModelProfile; got != "coder" {
		t.Errorf("model_profile = %q, want coder", got)
	}
	profiles := string(files["WF/PROFILES.md"])
	if !strings.Contains(profiles, "make arb-samples") || !strings.Contains(profiles, "must not be edited") {
		t.Errorf("PROFILES.md header is missing generated notice:\n%s", profiles)
	}
	if !strings.Contains(profiles, "| coder | agent | claude-code | claude-sonnet-5-6 |") {
		t.Errorf("PROFILES.md missing coder role row:\n%s", profiles)
	}
	for _, rel := range []string{"_lib/arb/a.sh", "_lib/arb/b.sh", "_lib/arb/c.sh", "_lib/arb/preamble.md"} {
		if _, ok := files[rel]; !ok {
			t.Errorf("generated files missing %s", rel)
		}
	}
	if string(files["_lib/arb/a.sh"]) != ". \"$HERE/b.sh\"\nsh \"$HERE/c.sh\"\n" {
		t.Errorf("lib file not copied byte for byte: %q", files["_lib/arb/a.sh"])
	}
	if string(files["WF/prompt.md"]) != "{{include:@lib/arb/preamble.md}}\n" {
		t.Errorf("prompt file not copied byte for byte: %q", files["WF/prompt.md"])
	}
}

func TestGenerateLibClosureIsTransitiveAndFailsOnMissing(t *testing.T) {
	export := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "setup", "type": "transform", "config": {"operations": [{"variable": "doer_family", "operation": "set", "value": "deepseek"}]}},
    {"id": "judge", "type": "script", "config": {"scriptFile": "@lib/arb/a.sh", "args": ["--judge-family", "gpt"]}}
  ],
  "edges": []
}`)
	writeFile(t, filepath.Join(lib, "a.sh"), `. "$HERE/b.sh"
`)
	writeFile(t, filepath.Join(lib, "b.sh"), `RUNNER="$HERE/c.sh"
`)
	writeFile(t, filepath.Join(lib, "c.sh"), "c\n")

	files, err := Generate(export, lib, testTable())
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, rel := range []string{"_lib/arb/a.sh", "_lib/arb/b.sh", "_lib/arb/c.sh"} {
		if _, ok := files[rel]; !ok {
			t.Errorf("transitive closure missing %s", rel)
		}
	}

	if err := os.Remove(filepath.Join(lib, "c.sh")); err != nil {
		t.Fatal(err)
	}
	got, err := Generate(export, lib, testTable())
	if err == nil {
		t.Fatal("Generate succeeded with a missing transitive lib file")
	}
	if len(got) != 0 {
		t.Fatalf("Generate returned %d files with an error, want nothing", len(got))
	}
}

func TestGenerateModelFreeProfilesHasNoAliasTable(t *testing.T) {
	export := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(export, "FREE", "workflow.json"), `{
  "name": "FREE",
  "description": "live description",
  "nodes": [
    {"id": "init", "type": "script", "config": {"scriptFile": "@lib/arb/a.sh"}, "label": "init"}
  ],
  "edges": []
}`)
	writeFile(t, filepath.Join(lib, "a.sh"), "a\n")
	tbl := Table{
		Workflows:    []string{"FREE"},
		Roles:        map[string]string{},
		RoleFamilies: map[string]RoleFamily{},
		Literals:     map[string][]LiteralEntry{"FREE": nil},
		Routes:       map[string][]RouteEntry{},
		Descriptions: map[string]DescriptionEntry{"FREE": {Live: "live description", Bundled: "bundled description"}},
		Labels:       map[string][]LabelEntry{},
	}
	files, err := Generate(export, lib, tbl)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	profiles := string(files["FREE/PROFILES.md"])
	if !strings.Contains(profiles, "make arb-samples") || !strings.Contains(profiles, "must not be edited") {
		t.Errorf("PROFILES.md header is missing generated notice:\n%s", profiles)
	}
	if strings.Contains(profiles, "| alias |") {
		t.Errorf("model-free workflow PROFILES.md must not carry an empty alias table:\n%s", profiles)
	}
	if !strings.Contains(profiles, "no model profiles") {
		t.Errorf("model-free workflow PROFILES.md should say it uses no model profiles:\n%s", profiles)
	}
}
