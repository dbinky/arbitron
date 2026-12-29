package arbgen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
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

func validGenerateTable() Table {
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
		Routes: map[string][]RouteEntry{
			"WF": {
				{Node: "cond", Field: "defaultOutput", Live: "no", Bundled: "none", Decision: "test"},
			},
		},
		Descriptions: map[string]DescriptionEntry{
			"WF": {Live: "live description", Bundled: "bundled description"},
		},
		Labels: map[string][]LabelEntry{
			"WF": {
				{Node: "agent", Field: "label", Live: "agent", Bundled: "Agent"},
			},
		},
	}
}

func writeValidGenerateFixture(t *testing.T) (export, lib string) {
	t.Helper()
	export = t.TempDir()
	lib = t.TempDir()
	writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "setup", "type": "transform", "config": {"operations": [{"variable": "doer_family", "operation": "set", "value": "deepseek"}]}, "label": "run"},
    {"id": "agent", "type": "agent_call", "config": {"model_profile": "LIVE-doer", "templateFile": "@lib/arb/prompt.md"}, "label": "agent"},
    {"id": "judge", "type": "script", "config": {"scriptFile": "@lib/arb/a.sh", "args": ["--judge-family", "gpt"]}, "label": "judge"},
    {"id": "cond", "type": "conditional", "config": {"conditions": [{"expression": "true", "output": "yes"}], "defaultOutput": "no"}, "label": "cond"}
  ],
  "edges": []
}`)
	writeFile(t, filepath.Join(export, "WF", "prompt.md"), "{{include:@lib/arb/preamble.md}}\n")
	writeFile(t, filepath.Join(lib, "a.sh"), "a\n")
	writeFile(t, filepath.Join(lib, "prompt.md"), "prompt\n")
	writeFile(t, filepath.Join(lib, "preamble.md"), "preamble\n")
	return export, lib
}

func rewriteFile(t *testing.T, path, old, replacement string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s does not contain %q", path, old)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, replacement, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func intPtr(v int) *int { return &v }

func TestLoadTableRejectsBadInput(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		_, err := LoadTable(filepath.Join(t.TempDir(), "missing.json"))
		if err == nil {
			t.Fatal("LoadTable succeeded for a missing file")
		}
	})
	t.Run("malformed json", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "table.json")
		writeFile(t, path, `{"workflows": [`)
		_, err := LoadTable(path)
		if err == nil {
			t.Fatal("LoadTable succeeded for malformed JSON")
		}
	})
}

func TestLoadTableReadsValidTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "table.json")
	writeFile(t, path, `{
  "workflows": ["WF"],
  "roles": {"LIVE-doer": "coder"},
  "role_families": {"coder": {"family": "claude", "model": "claude-sonnet-5-6"}},
  "literals": {"WF": [{"node": "setup", "pointer": "/config/value", "live": "deepseek", "action": "map", "role": "coder"}]},
  "routes": {"WF": [{"node": "cond", "field": "defaultOutput", "live": "no", "bundled": "none", "decision": "0102"}]},
  "descriptions": {"WF": {"live": "live", "bundled": "bundled"}},
  "labels": {"WF": [{"node": "agent", "field": "label", "live": "agent", "bundled": "Agent"}]}
}`)
	got, err := LoadTable(path)
	if err != nil {
		t.Fatalf("LoadTable: %v", err)
	}
	want := Table{
		Workflows:        []string{"WF"},
		Roles:            map[string]string{"LIVE-doer": "coder"},
		RoleFamilies:     map[string]RoleFamily{"coder": {Family: "claude", Model: "claude-sonnet-5-6"}},
		Literals:         map[string][]LiteralEntry{"WF": {{Node: "setup", Pointer: "/config/value", Live: "deepseek", Action: "map", Role: "coder"}}},
		Routes:           map[string][]RouteEntry{"WF": {{Node: "cond", Field: "defaultOutput", Live: "no", Bundled: "none", Decision: "0102"}}},
		Descriptions:     map[string]DescriptionEntry{"WF": {Live: "live", Bundled: "bundled"}},
		Labels:           map[string][]LabelEntry{"WF": {{Node: "agent", Field: "label", Live: "agent", Bundled: "Agent"}}},
		ProfileNotes:     nil,
		UnreachableNodes: nil,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("LoadTable() = %+v, want %+v", got, want)
	}
}

func TestGenerateRejectsBadInput(t *testing.T) {
	t.Run("valid fixture succeeds", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if len(files) == 0 {
			t.Fatal("Generate returned no files")
		}
	})

	cases := []struct {
		name   string
		mutate func(t *testing.T, export, lib string, tbl *Table)
	}{
		{"missing export workflow", func(t *testing.T, export, _ string, _ *Table) {
			if err := os.Remove(filepath.Join(export, "WF", "workflow.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"malformed export json", func(t *testing.T, export, _ string, _ *Table) {
			writeFile(t, filepath.Join(export, "WF", "workflow.json"), "{not json")
		}},
		{"export not an object", func(t *testing.T, export, _ string, _ *Table) {
			writeFile(t, filepath.Join(export, "WF", "workflow.json"), `[]`)
		}},
		{"missing nodes array", func(t *testing.T, export, _ string, _ *Table) {
			writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{"name":"WF","description":"live description"}`)
		}},
		{"node not an object", func(t *testing.T, export, _ string, _ *Table) {
			writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{"name":"WF","description":"live description","nodes":["nope"],"edges":[]}`)
		}},
		{"duplicate node id", func(t *testing.T, export, _ string, _ *Table) {
			writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "setup", "type": "script", "config": {}},
    {"id": "setup", "type": "script", "config": {}}
  ],
  "edges": []
}`)
		}},
		{"model profile not a string", func(t *testing.T, export, _ string, _ *Table) {
			rewriteFile(t, filepath.Join(export, "WF", "workflow.json"), `"model_profile": "LIVE-doer"`, `"model_profile": 42`)
		}},
		{"model profile has no role", func(t *testing.T, export, _ string, _ *Table) {
			rewriteFile(t, filepath.Join(export, "WF", "workflow.json"), `"LIVE-doer"`, `"LIVE-ghost"`)
		}},
		{"model profile role missing role_families", func(t *testing.T, _, _ string, tbl *Table) {
			tbl.Roles["LIVE-doer"] = "ghost"
		}},
		{"missing descriptions entry", func(t *testing.T, _, _ string, tbl *Table) {
			delete(tbl.Descriptions, "WF")
		}},
		{"description live mismatch", func(t *testing.T, _, _ string, tbl *Table) {
			entry := tbl.Descriptions["WF"]
			entry.Live = "does-not-match"
			tbl.Descriptions["WF"] = entry
		}},
		{"duplicate literal entry", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Literals["WF"]
			tbl.Literals["WF"] = append(entries, entries[0])
		}},
		{"literal live not family token", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Literals["WF"]
			entries[0].Live = "rust"
			tbl.Literals["WF"] = entries
		}},
		{"literal names unknown node", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Literals["WF"]
			entries[0].Node = "ghost"
			tbl.Literals["WF"] = entries
		}},
		{"literal pointer missing", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Literals["WF"]
			entries[0].Pointer = "/config/operations/9/value"
			tbl.Literals["WF"] = entries
		}},
		{"literal value mismatch", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Literals["WF"]
			entries[0].Live = "claude"
			tbl.Literals["WF"] = entries
		}},
		{"literal pointer missing leading slash", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Literals["WF"]
			entries[0].Pointer = "config/operations/0/value"
			tbl.Literals["WF"] = entries
		}},
		{"literal pointer missing map key", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Literals["WF"]
			entries[0].Pointer = "/config/missing/value"
			tbl.Literals["WF"] = entries
		}},
		{"literal pointer traverses scalar", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Literals["WF"]
			entries[0].Pointer = "/config/operations/0/value/extra"
			tbl.Literals["WF"] = entries
		}},
		{"literal maps unknown role", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Literals["WF"]
			entries[0].Role = "ghost"
			tbl.Literals["WF"] = entries
		}},
		{"literal maps role with empty family", func(t *testing.T, _, _ string, tbl *Table) {
			rf := tbl.RoleFamilies["coder"]
			rf.Family = ""
			tbl.RoleFamilies["coder"] = rf
		}},
		{"kept literal without reason", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Literals["WF"]
			entries[1].Reason = "   "
			tbl.Literals["WF"] = entries
		}},
		{"literal unknown action", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Literals["WF"]
			entries[0].Action = "rename"
			tbl.Literals["WF"] = entries
		}},
		{"unlisted family literal", func(t *testing.T, export, _ string, _ *Table) {
			rewriteFile(t, filepath.Join(export, "WF", "workflow.json"), `"gpt"]`, `"gpt", "glm"]`)
		}},
		{"route names unknown node", func(t *testing.T, _, _ string, tbl *Table) {
			tbl.Routes["WF"] = []RouteEntry{{Node: "ghost", Field: "defaultOutput", Live: "no", Bundled: "none"}}
		}},
		{"route node has no config", func(t *testing.T, export, _ string, tbl *Table) {
			rewriteFile(t, filepath.Join(export, "WF", "workflow.json"), `"nodes": [`, `"nodes": [ {"id": "nocfg", "type": "script"},`)
			tbl.Routes["WF"] = []RouteEntry{{Node: "nocfg", Field: "defaultOutput", Live: "no", Bundled: "none"}}
		}},
		{"route unknown field", func(t *testing.T, _, _ string, tbl *Table) {
			tbl.Routes["WF"] = []RouteEntry{{Node: "cond", Field: "bogus", Live: "no", Bundled: "none"}}
		}},
		{"route condition index out of range", func(t *testing.T, _, _ string, tbl *Table) {
			tbl.Routes["WF"] = []RouteEntry{{Node: "cond", Field: "output", Condition: intPtr(5), Live: "yes", Bundled: "no"}}
		}},
		{"route condition index negative", func(t *testing.T, _, _ string, tbl *Table) {
			tbl.Routes["WF"] = []RouteEntry{{Node: "cond", Field: "output", Condition: intPtr(-1), Live: "yes", Bundled: "no"}}
		}},
		{"route condition is not an object", func(t *testing.T, export, _ string, tbl *Table) {
			rewriteFile(t, filepath.Join(export, "WF", "workflow.json"), `"conditions": [{"expression": "true", "output": "yes"}]`, `"conditions": ["not-an-object"]`)
			tbl.Routes["WF"] = []RouteEntry{{Node: "cond", Field: "output", Condition: intPtr(0), Live: "yes", Bundled: "ok"}}
		}},
		{"route live mismatch", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Routes["WF"]
			entries[0].Live = "wrong"
			tbl.Routes["WF"] = entries
		}},
		{"label names unknown node", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Labels["WF"]
			entries = append(entries, LabelEntry{Node: "ghost", Field: "label", Live: "x", Bundled: "y"})
			tbl.Labels["WF"] = entries
		}},
		{"label unknown field", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Labels["WF"]
			entries[0].Field = "title"
			tbl.Labels["WF"] = entries
		}},
		{"label live mismatch", func(t *testing.T, _, _ string, tbl *Table) {
			entries := tbl.Labels["WF"]
			entries[0].Live = "wrong"
			tbl.Labels["WF"] = entries
		}},
		{"missing lib referenced in workflow", func(t *testing.T, _, lib string, _ *Table) {
			if err := os.Remove(filepath.Join(lib, "a.sh")); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing lib referenced in prompt", func(t *testing.T, _, lib string, _ *Table) {
			if err := os.Remove(filepath.Join(lib, "preamble.md")); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing lib directory", func(t *testing.T, _, lib string, _ *Table) {
			if err := os.RemoveAll(lib); err != nil {
				t.Fatal(err)
			}
		}},
		{"referenced lib is a directory", func(t *testing.T, _, lib string, _ *Table) {
			if err := os.Remove(filepath.Join(lib, "a.sh")); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(lib, "a.sh"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"failure after earlier workflow returns nothing", func(t *testing.T, _, _ string, tbl *Table) {
			tbl.Workflows = append(tbl.Workflows, "MISSING")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			export, lib := writeValidGenerateFixture(t)
			tbl := validGenerateTable()
			tc.mutate(t, export, lib, &tbl)
			files, err := Generate(export, lib, tbl)
			if err == nil {
				t.Fatal("Generate succeeded, want an error")
			}
			if len(files) != 0 {
				t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
			}
		})
	}
}

func TestGenerateLibClosureResolvesSiblingRelativeToIncludingDirectory(t *testing.T) {
	export := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "setup", "type": "transform", "config": {"operations": [{"variable": "doer_family", "operation": "set", "value": "deepseek"}]}},
    {"id": "judge", "type": "script", "config": {"scriptFile": "@lib/arb/nested/a.sh", "args": ["--judge-family", "gpt"]}}
  ],
  "edges": []
}`)
	writeFile(t, filepath.Join(lib, "nested", "a.sh"), `. "$HERE/b.sh"
`)
	writeFile(t, filepath.Join(lib, "nested", "b.sh"), `RUNNER="${HERE}/c.sh"
`)
	writeFile(t, filepath.Join(lib, "nested", "c.sh"), "c\n")

	tbl := validGenerateTable()
	tbl.Routes["WF"] = nil
	tbl.Labels["WF"] = nil
	files, err := Generate(export, lib, tbl)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, rel := range []string{"_lib/arb/nested/a.sh", "_lib/arb/nested/b.sh", "_lib/arb/nested/c.sh"} {
		if _, ok := files[rel]; !ok {
			t.Errorf("nested lib closure missing %s (got %v)", rel, files)
		}
	}
}

func TestGenerateLibClosureTerminatesOnCycle(t *testing.T) {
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
	writeFile(t, filepath.Join(lib, "a.sh"), `sh "$HERE/b.sh"
`)
	writeFile(t, filepath.Join(lib, "b.sh"), `. "$HERE/a.sh"
. "$HERE/c.sh"
`)
	writeFile(t, filepath.Join(lib, "c.sh"), "c\n")

	tbl := validGenerateTable()
	tbl.Routes["WF"] = nil
	tbl.Labels["WF"] = nil
	files, err := Generate(export, lib, tbl)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, rel := range []string{"_lib/arb/a.sh", "_lib/arb/b.sh", "_lib/arb/c.sh"} {
		if _, ok := files[rel]; !ok {
			t.Errorf("cyclic lib closure missing %s", rel)
		}
	}
}

func TestGenerateLibClosureDeduplicatesSharedSibling(t *testing.T) {
	export := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "setup", "type": "transform", "config": {"operations": [{"variable": "doer_family", "operation": "set", "value": "deepseek"}]}},
    {"id": "judge", "type": "script", "config": {"scriptFile": "@lib/arb/a.sh", "args": ["--judge-family", "gpt", "see @lib/arb/b.sh"]}}
  ],
  "edges": []
}`)
	writeFile(t, filepath.Join(lib, "a.sh"), `sh "$HERE/shared.sh"
sh "$HERE/shared.sh"
`)
	writeFile(t, filepath.Join(lib, "b.sh"), `sh "$HERE/shared.sh"
`)
	writeFile(t, filepath.Join(lib, "shared.sh"), "shared\n")

	files, err := Generate(export, lib, testTable())
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, rel := range []string{"_lib/arb/a.sh", "_lib/arb/b.sh", "_lib/arb/shared.sh"} {
		if _, ok := files[rel]; !ok {
			t.Errorf("closure missing %s (got %v)", rel, files)
		}
	}
	if got := string(files["_lib/arb/shared.sh"]); got != "shared\n" {
		t.Errorf("_lib/arb/shared.sh = %q, want shared", got)
	}
}

func TestGenerateLibClosureDynamicReferenceNamesIncludingFileAndLine(t *testing.T) {
	export, lib := writeValidGenerateFixture(t)
	writeFile(t, filepath.Join(lib, "a.sh"), `. "$HERE/b.sh"
`)
	writeFile(t, filepath.Join(lib, "b.sh"), "# line 1\n# line 2\n# line 3\n$HERE/$dynamic\n")
	files, err := Generate(export, lib, validGenerateTable())
	if err == nil {
		t.Fatal("Generate succeeded for a dynamic reference in a transitive lib file")
	}
	for _, want := range []string{"b.sh:4", "dynamic"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}
	if len(files) != 0 {
		t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
	}
}

func TestValidateLibRefRejectsMalformedPaths(t *testing.T) {
	for _, ref := range []string{"", `a\b`, "a\x00b", "/abs", "a//b", "./a", "a/../b", "a/.."} {
		if err := validateLibRef(ref); err == nil {
			t.Errorf("validateLibRef(%q) = nil, want error", ref)
		}
	}
	for _, ref := range []string{"a.sh", "nested/a.sh", "a..b"} {
		if err := validateLibRef(ref); err != nil {
			t.Errorf("validateLibRef(%q) = %v, want nil", ref, err)
		}
	}
}

func TestGenerateProfilesDefaultsKindAndBackend(t *testing.T) {
	export := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "plain", "type": "script"},
    {"id": "no-profile", "type": "script", "config": {"scriptFile": "local.sh"}},
    {"id": "g", "type": "agent_call", "config": {"model_profile": "LIVE-gpt"}},
    {"id": "c", "type": "agent_call", "config": {"model_profile": "LIVE-claude"}}
  ],
  "edges": []
}`)
	tbl := Table{
		Workflows: []string{"WF"},
		Roles:     map[string]string{"LIVE-gpt": "gpt-role", "LIVE-claude": "claude-role"},
		RoleFamilies: map[string]RoleFamily{
			"gpt-role":    {Family: "gpt", Model: "gpt-6.2-sol"},
			"claude-role": {Family: "claude", Model: "claude-sonnet-5-6"},
		},
		Literals:     map[string][]LiteralEntry{"WF": nil},
		Routes:       map[string][]RouteEntry{"WF": nil},
		Descriptions: map[string]DescriptionEntry{"WF": {Live: "live description", Bundled: "bundled description"}},
		Labels:       map[string][]LabelEntry{"WF": nil},
	}
	files, err := Generate(export, lib, tbl)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	profiles := string(files["WF/PROFILES.md"])
	for _, want := range []string{
		"| gpt-role | agent | codex | gpt-6.2-sol | g |",
		"| claude-role | agent | claude-code | claude-sonnet-5-6 | c |",
	} {
		if !strings.Contains(profiles, want) {
			t.Errorf("PROFILES.md missing row %q:\n%s", want, profiles)
		}
	}
}

func TestGenerateRewritesEscapedPointerAndCopiesNestedSupportingFile(t *testing.T) {
	export := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "setup", "type": "transform", "config": {"a/b~c": "deepseek"}},
    {"id": "judge", "type": "script", "config": {"args": ["gpt"]}}
  ],
  "edges": []
}`)
	writeFile(t, filepath.Join(export, "WF", "prompts", "extra.md"), "{{include:@lib/arb/nested.sh}}\n")
	writeFile(t, filepath.Join(lib, "nested.sh"), "nested\n")
	tbl := Table{
		Workflows:    []string{"WF"},
		Roles:        map[string]string{},
		RoleFamilies: map[string]RoleFamily{"coder": {Family: "claude", Model: "claude-sonnet-5-6"}},
		Literals: map[string][]LiteralEntry{"WF": {
			{Node: "setup", Pointer: "/config/a~1b~0c", Live: "deepseek", Action: "map", Role: "coder"},
			{Node: "judge", Pointer: "/config/args/0", Live: "gpt", Action: "keep", Reason: "kept"},
		}},
		Routes:       map[string][]RouteEntry{"WF": nil},
		Descriptions: map[string]DescriptionEntry{"WF": {Live: "live description", Bundled: "bundled description"}},
		Labels:       map[string][]LabelEntry{"WF": nil},
	}
	files, err := Generate(export, lib, tbl)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	var root struct {
		Nodes []struct {
			ID     string `json:"id"`
			Config struct {
				Escaped string `json:"a/b~c"`
			} `json:"config"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(files["WF/workflow.json"], &root); err != nil {
		t.Fatal(err)
	}
	if got := root.Nodes[0].Config.Escaped; got != "claude" {
		t.Errorf("escaped key literal = %q, want claude", got)
	}
	if got := string(files["WF/prompts/extra.md"]); got != "{{include:@lib/arb/nested.sh}}\n" {
		t.Errorf("nested supporting file = %q", got)
	}
	if _, ok := files["_lib/arb/nested.sh"]; !ok {
		t.Error("nested supporting file's lib reference was not collected")
	}
}

func TestGenerateProfilesRendersWorkflowNoteAndSkipsUnreachableNodes(t *testing.T) {
	export, lib := writeValidGenerateFixture(t)
	rewriteFile(t, filepath.Join(export, "WF", "workflow.json"), `{"id": "cond"`, `{"id": "review", "type": "agent_call", "config": {"model_profile": "LIVE-judge"}, "label": "review"},
    {"id": "review2", "type": "agent_call", "config": {"model_profile": "LIVE-judge"}, "label": "review2"},
    {"id": "cond"`)
	tbl := validGenerateTable()
	tbl.Roles["LIVE-judge"] = "judge"
	tbl.RoleFamilies["judge"] = RoleFamily{Family: "gpt", Model: "gpt-6.2-sol", Kind: "agent", Backend: "codex"}
	tbl.ProfileNotes = map[string]string{
		"WF": "On a two-family install an R3 pass is reviewed by GPT; a review within the fix budget then stops for a decision request, and a review over it promotes the fix to ARB-slice (decision 0141).",
	}
	tbl.UnreachableNodes = map[string][]string{"WF": {"review2"}}

	files, err := Generate(export, lib, tbl)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	profiles := string(files["WF/PROFILES.md"])
	if !strings.Contains(profiles, "| judge | agent | codex | gpt-6.2-sol | review |") {
		t.Errorf("PROFILES.md judge row missing or includes unreachable node:\n%s", profiles)
	}
	if strings.Contains(profiles, "review2") {
		t.Errorf("PROFILES.md lists unreachable node review2:\n%s", profiles)
	}
	tableLast := strings.LastIndex(profiles, "|\n")
	noteAt := strings.Index(profiles, "On a two-family install")
	if noteAt < 0 {
		t.Fatalf("PROFILES.md missing workflow note:\n%s", profiles)
	}
	if tableLast >= 0 && noteAt < tableLast {
		t.Errorf("workflow note must appear after the alias table:\n%s", profiles)
	}
}

func writeLibEscapeFixture(t *testing.T, scriptRef string) (export, lib, outside string) {
	t.Helper()
	root := t.TempDir()
	export = filepath.Join(root, "export")
	lib = filepath.Join(root, "lib")
	outside = filepath.Join(root, "outside.txt")
	writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "setup", "type": "transform", "config": {"operations": [{"variable": "doer_family", "operation": "set", "value": "deepseek"}]}, "label": "run"},
    {"id": "agent", "type": "agent_call", "config": {"model_profile": "LIVE-doer", "templateFile": "@lib/arb/prompt.md"}, "label": "agent"},
    {"id": "judge", "type": "script", "config": {"scriptFile": "`+scriptRef+`", "args": ["--judge-family", "gpt"]}, "label": "judge"},
    {"id": "cond", "type": "conditional", "config": {"conditions": [{"expression": "true", "output": "yes"}], "defaultOutput": "no"}, "label": "cond"}
  ],
  "edges": []
}`)
	writeFile(t, filepath.Join(lib, "prompt.md"), "prompt\n")
	writeFile(t, filepath.Join(lib, "preamble.md"), "preamble\n")
	writeFile(t, outside, "outside secret\n")
	return export, lib, outside
}

func TestGenerateRejectsEscapingLibReferences(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, lib, outside string) string
	}{
		{"direct traversal", func(t *testing.T, lib, outside string) string {
			return "@lib/arb/../outside.txt"
		}},
		{"direct rooted", func(t *testing.T, lib, outside string) string {
			return "@lib/arb//outside.txt"
		}},
		{"direct dot segment", func(t *testing.T, lib, outside string) string {
			return "@lib/arb/./prompt.md"
		}},
		{"direct escaping symlink", func(t *testing.T, lib, outside string) string {
			if err := os.Symlink(outside, filepath.Join(lib, "escape.sh")); err != nil {
				t.Fatal(err)
			}
			return "@lib/arb/escape.sh"
		}},
		{"transitive traversal", func(t *testing.T, lib, outside string) string {
			writeFile(t, filepath.Join(lib, "a.sh"), ". \"$HERE/../outside.txt\"\n")
			return "@lib/arb/a.sh"
		}},
		{"transitive escaping symlink", func(t *testing.T, lib, outside string) string {
			writeFile(t, filepath.Join(lib, "a.sh"), "sh \"$HERE/escape.sh\"\n")
			if err := os.Symlink(outside, filepath.Join(lib, "escape.sh")); err != nil {
				t.Fatal(err)
			}
			return "@lib/arb/a.sh"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			export, lib, outside := writeLibEscapeFixture(t, "@lib/arb/a.sh")
			scriptRef := tc.setup(t, lib, outside)
			rewriteFile(t, filepath.Join(export, "WF", "workflow.json"), `"@lib/arb/a.sh"`, `"`+scriptRef+`"`)
			files, err := Generate(export, lib, validGenerateTable())
			if err == nil {
				t.Fatal("Generate succeeded for an escaping lib reference, want an error")
			}
			if len(files) != 0 {
				t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
			}
		})
	}
}

func TestGenerateLibClosureAllowsCleanSibling(t *testing.T) {
	export, lib, _ := writeLibEscapeFixture(t, "@lib/arb/a.sh")
	writeFile(t, filepath.Join(lib, "a.sh"), ". \"$HERE/b.sh\"\n")
	writeFile(t, filepath.Join(lib, "b.sh"), "b\n")
	files, err := Generate(export, lib, validGenerateTable())
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if _, ok := files["_lib/arb/b.sh"]; !ok {
		t.Fatalf("clean sibling not followed; got %v", files)
	}
}

func TestGenerateRejectsMalformedLibReferences(t *testing.T) {
	t.Run("manifest backslash suffix ends the reference", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		rewriteFile(t, filepath.Join(export, "WF", "workflow.json"), `"@lib/arb/a.sh"`, `"@lib/arb/a.sh\\bad"`)
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if _, ok := files["_lib/arb/a.sh"]; !ok {
			t.Errorf("backslash suffix did not end at a.sh; got %v", files)
		}
		if _, ok := files["_lib/arb/a.sh\\bad"]; ok {
			t.Error("backslash suffix was treated as part of the reference")
		}
	})

	t.Run("prompt backslash suffix ends the reference", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(export, "WF", "prompt.md"), "{{include:@lib/arb/preamble.md\\bad}}\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if _, ok := files["_lib/arb/preamble.md"]; !ok {
			t.Errorf("backslash suffix did not end at preamble.md; got %v", files)
		}
		if _, ok := files["_lib/arb/preamble.md\\bad"]; ok {
			t.Error("prompt backslash suffix was treated as part of the reference")
		}
	})

	t.Run("transitive backslash suffix ends the reference", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), ". \"$HERE/b.sh\\bad\"\n")
		writeFile(t, filepath.Join(lib, "b.sh"), "b\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if _, ok := files["_lib/arb/b.sh"]; !ok {
			t.Errorf("backslash suffix did not end at b.sh; got %v", files)
		}
		if _, ok := files["_lib/arb/b.sh\\bad"]; ok {
			t.Error("backslash suffix was treated as part of the sibling reference")
		}
	})
}

func TestGenerateAcceptsLibFilenamesWithSpaces(t *testing.T) {
	export := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "agent", "type": "agent_call", "config": {"templateFile": "@lib/arb/prompt file.md"}},
    {"id": "judge", "type": "script", "config": {"scriptFile": "@lib/arb/my script.sh"}}
  ],
  "edges": []
}`)
	writeFile(t, filepath.Join(lib, "my"), ". \"$HERE/sibling file.sh\"\n")
	writeFile(t, filepath.Join(lib, "my script.sh"), "with space\n")
	writeFile(t, filepath.Join(lib, "sibling"), "sib\n")
	writeFile(t, filepath.Join(lib, "sibling file.sh"), "sib with space\n")
	writeFile(t, filepath.Join(lib, "prompt"), "prompt\n")
	writeFile(t, filepath.Join(lib, "prompt file.md"), "prompt with space\n")
	tbl := Table{
		Workflows:    []string{"WF"},
		Roles:        map[string]string{},
		RoleFamilies: map[string]RoleFamily{},
		Literals:     map[string][]LiteralEntry{"WF": nil},
		Routes:       map[string][]RouteEntry{"WF": nil},
		Descriptions: map[string]DescriptionEntry{"WF": {Live: "live description", Bundled: "bundled description"}},
		Labels:       map[string][]LabelEntry{"WF": nil},
	}
	files, err := Generate(export, lib, tbl)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	want := map[string]string{
		"_lib/arb/my":      ". \"$HERE/sibling file.sh\"\n",
		"_lib/arb/sibling": "sib\n",
		"_lib/arb/prompt":  "prompt\n",
	}
	for rel, body := range want {
		got, ok := files[rel]
		if !ok {
			t.Errorf("generated files missing %s (got %v)", rel, files)
			continue
		}
		if string(got) != body {
			t.Errorf("%s = %q, want %q", rel, got, body)
		}
	}
	for _, rel := range []string{"_lib/arb/my script.sh", "_lib/arb/sibling file.sh", "_lib/arb/prompt file.md"} {
		if _, ok := files[rel]; ok {
			t.Errorf("whitespace did not end the token; included %s", rel)
		}
	}
}

func TestGenerateManifestLibRefUsesCompleteDecodedPath(t *testing.T) {
	cases := []struct {
		name   string
		suffix string
	}{
		{"apostrophe suffix", "'new"},
		{"double quote suffix", "\"new"},
		{"closing brace suffix", "}new"},
		{"whitespace suffix", " new"},
		{"backtick suffix", "`new"},
	}
	for _, tc := range cases {
		t.Run(tc.name+" ends the reference", func(t *testing.T) {
			export, lib := writeValidGenerateFixture(t)
			writeFile(t, filepath.Join(lib, "gates.sh"), "gates\n")
			writeFile(t, filepath.Join(lib, "gates.sh"+tc.suffix), "complete name\n")
			value, err := json.Marshal("@lib/arb/gates.sh" + tc.suffix)
			if err != nil {
				t.Fatal(err)
			}
			rewriteFile(t, filepath.Join(export, "WF", "workflow.json"), `"@lib/arb/a.sh"`, string(value))
			files, err := Generate(export, lib, validGenerateTable())
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			if got := string(files["_lib/arb/gates.sh"]); got != "gates\n" {
				t.Errorf("_lib/arb/gates.sh = %q, want gates", got)
			}
			if _, ok := files["_lib/arb/gates.sh"+tc.suffix]; ok {
				t.Errorf("%s suffix was treated as part of the reference", tc.name)
			}
		})
	}
}

func TestGenerateShellHereRefRespectsQuotingBoundaries(t *testing.T) {
	t.Run("quoted semicolon suffix ends the reference", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "gates.sh"), "gates\n")
		writeFile(t, filepath.Join(lib, "gates.sh;missing"), "quoted name\n")
		writeFile(t, filepath.Join(lib, "a.sh"), ". \"$HERE/gates.sh;missing\"\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if got := string(files["_lib/arb/gates.sh"]); got != "gates\n" {
			t.Errorf("_lib/arb/gates.sh = %q, want gates", got)
		}
		if _, ok := files["_lib/arb/gates.sh;missing"]; ok {
			t.Error("quoted semicolon suffix was treated as part of the reference")
		}
	})

	t.Run("quoted braced semicolon suffix ends the reference", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "gates.sh"), "gates\n")
		writeFile(t, filepath.Join(lib, "gates.sh;missing"), "quoted name\n")
		writeFile(t, filepath.Join(lib, "a.sh"), ". \"${HERE}/gates.sh;missing\"\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if got := string(files["_lib/arb/gates.sh"]); got != "gates\n" {
			t.Errorf("_lib/arb/gates.sh = %q, want gates", got)
		}
		if _, ok := files["_lib/arb/gates.sh;missing"]; ok {
			t.Error("braced quoted semicolon suffix was treated as part of the reference")
		}
	})

	t.Run("unquoted semicolon ends the reference", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "gates.sh"), "gates\n")
		writeFile(t, filepath.Join(lib, "a.sh"), "sh $HERE/gates.sh;missing\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if got := string(files["_lib/arb/gates.sh"]); got != "gates\n" {
			t.Errorf("_lib/arb/gates.sh = %q, want gates", got)
		}
		if _, ok := files["_lib/arb/gates.sh;missing"]; ok {
			t.Error("unquoted semicolon suffix was treated as part of the path")
		}
	})
}

func TestGeneratePromptLibRefRespectsQuotingBoundaries(t *testing.T) {
	export, lib := writeValidGenerateFixture(t)
	writeFile(t, filepath.Join(lib, "a.sh"), "a\n")
	writeFile(t, filepath.Join(export, "WF", "prompt.md"), "See \"@lib/arb/a.sh\" and '@lib/arb/preamble.md' for details.\n")
	files, err := Generate(export, lib, validGenerateTable())
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, rel := range []string{"_lib/arb/a.sh", "_lib/arb/preamble.md"} {
		if _, ok := files[rel]; !ok {
			t.Errorf("prompt quoted reference did not include %s", rel)
		}
	}
}

func TestGenerateShellHereRefIgnoresApostrophesInComments(t *testing.T) {
	t.Run("sibling is included when present", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), "# Don't remove this dependency\n. \"$HERE/required.sh\"\n")
		writeFile(t, filepath.Join(lib, "required.sh"), "required\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if got := string(files["_lib/arb/required.sh"]); got != "required\n" {
			t.Errorf("_lib/arb/required.sh = %q, want required", got)
		}
	})

	t.Run("generation fails when missing", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), "# Don't remove this dependency\n. \"$HERE/required.sh\"\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err == nil {
			t.Fatal("Generate succeeded with a missing sibling after an apostrophe in a comment")
		}
		if len(files) != 0 {
			t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
		}
	})
}

func TestGeneratePromptIncludeFollowsEngineParsing(t *testing.T) {
	t.Run("trailing whitespace is trimmed", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(export, "WF", "prompt.md"), "{{include:@lib/arb/preamble.md   }}\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if got := string(files["_lib/arb/preamble.md"]); got != "preamble\n" {
			t.Errorf("_lib/arb/preamble.md = %q, want preamble", got)
		}
	})

	t.Run("surrounding whitespace is trimmed", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(export, "WF", "prompt.md"), "{{include:  @lib/arb/preamble.md  }}\n")
		if _, err := Generate(export, lib, validGenerateTable()); err != nil {
			t.Fatalf("Generate: %v", err)
		}
	})

	t.Run("apostrophe ends the include path token", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "preamble.md"), "preamble\n")
		writeFile(t, filepath.Join(lib, "preamble.md'quoted"), "quoted\n")
		writeFile(t, filepath.Join(export, "WF", "prompt.md"), "{{include:@lib/arb/preamble.md'quoted}}\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if got := string(files["_lib/arb/preamble.md"]); got != "preamble\n" {
			t.Errorf("_lib/arb/preamble.md = %q, want preamble", got)
		}
		if _, ok := files["_lib/arb/preamble.md'quoted"]; ok {
			t.Error("apostrophe suffix was treated as part of the include path")
		}
	})
}

func TestGenerateShellHereRefHandlesQuotedHereDocument(t *testing.T) {
	const script = "cat > out <<'PY'\nit's plain text, not shell\nPY\n. \"$HERE/required.sh\"\n"

	t.Run("sibling after a quoted here-document is included", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), script)
		writeFile(t, filepath.Join(lib, "required.sh"), "required\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if got := string(files["_lib/arb/required.sh"]); got != "required\n" {
			t.Errorf("_lib/arb/required.sh = %q, want required", got)
		}
	})

	t.Run("missing sibling after a quoted here-document fails generation", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), script)
		files, err := Generate(export, lib, validGenerateTable())
		if err == nil {
			t.Fatal("Generate succeeded with a missing sibling after a quoted here-document")
		}
		if len(files) != 0 {
			t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
		}
	})

	t.Run("references inside a quoted here-document are dependencies", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), "cat > out <<'PY'\n. \"$HERE/not-a-dependency.sh\"\nPY\n")
		writeFile(t, filepath.Join(lib, "not-a-dependency.sh"), "dep\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if got := string(files["_lib/arb/not-a-dependency.sh"]); got != "dep\n" {
			t.Errorf("_lib/arb/not-a-dependency.sh = %q, want dep", got)
		}
		if err := os.Remove(filepath.Join(lib, "not-a-dependency.sh")); err != nil {
			t.Fatal(err)
		}
		files, err = Generate(export, lib, validGenerateTable())
		if err == nil {
			t.Fatal("Generate succeeded with a missing reference inside a quoted here-document")
		}
		if len(files) != 0 {
			t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
		}
	})
}

func TestGenerateShellHereRefHandlesArithmeticAndHereDocSubstitutions(t *testing.T) {
	const arithmetic = "n=$((1 << 2))\n. \"$HERE/required.sh\"\n"

	t.Run("sibling after arithmetic shift is included", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), arithmetic)
		writeFile(t, filepath.Join(lib, "required.sh"), "required\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if got := string(files["_lib/arb/required.sh"]); got != "required\n" {
			t.Errorf("_lib/arb/required.sh = %q, want required", got)
		}
	})

	t.Run("missing sibling after arithmetic shift fails generation", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), arithmetic)
		files, err := Generate(export, lib, validGenerateTable())
		if err == nil {
			t.Fatal("Generate succeeded with a missing sibling after an arithmetic shift")
		}
		if len(files) != 0 {
			t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
		}
	})

	const unquotedSubstitution = "cat <<EOF > out\n$(. \"$HERE/required.sh\")\nEOF\n"

	t.Run("sibling reached by unquoted here-document command substitution is included", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), unquotedSubstitution)
		writeFile(t, filepath.Join(lib, "required.sh"), "required\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if got := string(files["_lib/arb/required.sh"]); got != "required\n" {
			t.Errorf("_lib/arb/required.sh = %q, want required", got)
		}
	})

	t.Run("missing sibling reached by unquoted here-document command substitution fails generation", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), unquotedSubstitution)
		files, err := Generate(export, lib, validGenerateTable())
		if err == nil {
			t.Fatal("Generate succeeded with a missing sibling in unquoted here-document command substitution")
		}
		if len(files) != 0 {
			t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
		}
	})

	const unquotedBacktick = "cat <<EOF > out\n`sh \"$HERE/required.sh\"`\nEOF\n"

	t.Run("sibling reached by unquoted here-document backtick substitution is included", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), unquotedBacktick)
		writeFile(t, filepath.Join(lib, "required.sh"), "required\n")
		files, err := Generate(export, lib, validGenerateTable())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if got := string(files["_lib/arb/required.sh"]); got != "required\n" {
			t.Errorf("_lib/arb/required.sh = %q, want required", got)
		}
	})

	t.Run("missing sibling reached by unquoted here-document backtick substitution fails generation", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		writeFile(t, filepath.Join(lib, "a.sh"), unquotedBacktick)
		files, err := Generate(export, lib, validGenerateTable())
		if err == nil {
			t.Fatal("Generate succeeded with a missing sibling in unquoted here-document backtick substitution")
		}
		if len(files) != 0 {
			t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
		}
	})
}

func TestGenerateRejectsFamilyLiteralOutsideNodes(t *testing.T) {
	cases := []struct {
		name  string
		value string
	}{
		{"input default", `"inputs": [{"name": "family", "default": "deepseek"}],`},
		{"nested metadata", `"metadata": {"preferred": {"family": "glm"}},`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			export, lib := writeValidGenerateFixture(t)
			rewriteFile(t, filepath.Join(export, "WF", "workflow.json"), `"nodes": [`, tc.value+"\n  \"nodes\": [")
			files, err := Generate(export, lib, validGenerateTable())
			if err == nil {
				t.Fatal("Generate succeeded with an unlisted family literal outside the nodes")
			}
			if len(files) != 0 {
				t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
			}
		})
	}
}

func TestGenerateRejectsEscapingExportSymlinksAndNonRegularFiles(t *testing.T) {
	t.Run("escaping symlink supporting file", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		outside := filepath.Join(t.TempDir(), "secret.txt")
		writeFile(t, outside, "outside secret\n")
		if err := os.Symlink(outside, filepath.Join(export, "WF", "leak.md")); err != nil {
			t.Fatal(err)
		}
		files, err := Generate(export, lib, validGenerateTable())
		if err == nil {
			t.Fatal("Generate succeeded for an escaping supporting-file symlink")
		}
		if len(files) != 0 {
			t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
		}
	})

	t.Run("escaping symlink workflow manifest", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		manifest, err := os.ReadFile(filepath.Join(export, "WF", "workflow.json"))
		if err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "workflow.json")
		writeFile(t, outside, string(manifest))
		if err := os.Remove(filepath.Join(export, "WF", "workflow.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(export, "WF", "workflow.json")); err != nil {
			t.Fatal(err)
		}
		files, err := Generate(export, lib, validGenerateTable())
		if err == nil {
			t.Fatal("Generate succeeded for an escaping workflow.json symlink")
		}
		if len(files) != 0 {
			t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
		}
	})

	t.Run("non-regular supporting file", func(t *testing.T) {
		export, lib := writeValidGenerateFixture(t)
		fifo := filepath.Join(export, "WF", "pipe")
		if err := syscall.Mkfifo(fifo, 0o644); err != nil {
			t.Fatal(err)
		}
		files, err := Generate(export, lib, validGenerateTable())
		if err == nil {
			t.Fatal("Generate succeeded for a non-regular supporting file")
		}
		if len(files) != 0 {
			t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
		}
	})
}

func TestGenerateLibClosureTextualTokenScan(t *testing.T) {
	export := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(export, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "setup", "type": "transform", "config": {"operations": [{"variable": "doer_family", "operation": "set", "value": "deepseek"}]}},
    {"id": "agent", "type": "agent_call", "config": {"model_profile": "LIVE-doer", "templateFile": "@lib/arb/prompt.md"}, "label": "agent"},
    {"id": "judge", "type": "script", "config": {"scriptFile": "@lib/arb/main.sh", "args": ["--judge-family", "gpt", "see @lib/arb/manifest-a.sh and @lib/arb/manifest-b.sh plus @lib/arb/path/with/slash.sh"]}, "label": "judge"}
  ],
  "edges": []
}`)
	writeFile(t, filepath.Join(export, "WF", "instr.md"), `@lib/arb/preamble.md
First @lib/arb/prompt-a.md and @lib/arb/prompt-b.md plus @lib/arb/prompt/slash.md end.
Boundaries @lib/arb/prompt-end.sh}new @lib/arb/prompt-quote.sh" @lib/arb/prompt-apostrophe.sh' @lib/arb/prompt-space.sh tail
`)
	writeFile(t, filepath.Join(lib, "main.sh"), `# comment names $HERE/comment.sh
if false; then sh "$HERE/dead.sh"; fi
cat <<EOF > out
$HERE/heredoc.sh
EOF
n=$(( $(sh "$HERE/arith.sh") + 1 ))
. "$HERE/source.sh"
sh ${HERE}/brace.sh
$HERE/close-brace.sh}new
"$HERE/quote-boundary.sh"
'$HERE/apostrophe-boundary.sh'
$HERE/space-boundary.sh extra
`)
	writeFile(t, filepath.Join(lib, "source.sh"), `sh "$HERE/transitive-only.sh"
`)

	expected := []string{
		"main.sh",
		"source.sh",
		"transitive-only.sh",
		"comment.sh",
		"dead.sh",
		"heredoc.sh",
		"arith.sh",
		"brace.sh",
		"close-brace.sh",
		"quote-boundary.sh",
		"apostrophe-boundary.sh",
		"space-boundary.sh",
		"prompt.md",
		"preamble.md",
		"prompt-a.md",
		"prompt-b.md",
		"prompt/slash.md",
		"prompt-end.sh",
		"prompt-quote.sh",
		"prompt-apostrophe.sh",
		"prompt-space.sh",
		"manifest-a.sh",
		"manifest-b.sh",
		"path/with/slash.sh",
	}
	for _, name := range expected {
		if name == "main.sh" || name == "source.sh" {
			continue
		}
		writeFile(t, filepath.Join(lib, filepath.FromSlash(name)), name+" body\n")
	}

	files, err := Generate(export, lib, testTable())
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	var got []string
	for rel := range files {
		if strings.HasPrefix(rel, "_lib/arb/") {
			got = append(got, strings.TrimPrefix(rel, "_lib/arb/"))
		}
	}
	sort.Strings(got)
	want := append([]string(nil), expected...)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("generated lib closure = %v, want %v", got, want)
	}
	if got := string(files["_lib/arb/comment.sh"]); got != "comment.sh body\n" {
		t.Errorf("comment.sh = %q, want byte-for-byte copy", got)
	}
	if got := string(files["_lib/arb/transitive-only.sh"]); got != "transitive-only.sh body\n" {
		t.Errorf("transitive-only.sh = %q, want byte-for-byte copy", got)
	}
	if got := string(files["_lib/arb/main.sh"]); !strings.HasPrefix(got, "# comment names $HERE/comment.sh\n") {
		t.Errorf("main.sh was not copied byte for byte: %q", got)
	}
}

func TestGenerateLibClosureScansNestedLibReferences(t *testing.T) {
	export, lib := writeValidGenerateFixture(t)
	writeFile(t, filepath.Join(lib, "prompt.md"), "{{include:@lib/arb/shared.md}}\n")
	writeFile(t, filepath.Join(lib, "shared.md"), "{{include:@lib/arb/deep.md}}\n")
	writeFile(t, filepath.Join(lib, "deep.md"), "deep\n")
	writeFile(t, filepath.Join(lib, "a.sh"), "sh \"$HERE/b.sh\"\n")
	writeFile(t, filepath.Join(lib, "b.sh"), "see @lib/arb/from-script.md\n")
	writeFile(t, filepath.Join(lib, "from-script.md"), "from script\n")

	files, err := Generate(export, lib, validGenerateTable())
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, rel := range []string{
		"_lib/arb/prompt.md",
		"_lib/arb/shared.md",
		"_lib/arb/deep.md",
		"_lib/arb/a.sh",
		"_lib/arb/b.sh",
		"_lib/arb/from-script.md",
	} {
		if _, ok := files[rel]; !ok {
			t.Errorf("transitive @lib/arb closure missing %s (got %v)", rel, files)
		}
	}

	if err := os.Remove(filepath.Join(lib, "deep.md")); err != nil {
		t.Fatal(err)
	}
	got, err := Generate(export, lib, validGenerateTable())
	if err == nil {
		t.Fatal("Generate succeeded with a missing nested @lib/arb reference")
	}
	if !strings.Contains(err.Error(), "deep.md") {
		t.Errorf("error %q does not name the missing nested reference deep.md", err.Error())
	}
	if len(got) != 0 {
		t.Fatalf("Generate returned %d files with an error, want nothing", len(got))
	}
}

func TestGenerateLibClosureErrors(t *testing.T) {
	cases := []struct {
		name      string
		script    string
		wantInErr []string
	}{
		{
			name:      "dynamic unbraced",
			script:    "# line 1\n# line 2\n$HERE/$x\n",
			wantInErr: []string{"a.sh:3"},
		},
		{
			name:      "dynamic braced",
			script:    "# line 1\n# line 2\n${HERE}/$x\n",
			wantInErr: []string{"a.sh:3"},
		},
		{
			name:      "dynamic quoted empty",
			script:    "# line 1\n# line 2\n\"$HERE/\"\n",
			wantInErr: []string{"a.sh:3"},
		},
		{
			name:      "missing reference in comment",
			script:    "# line 1\n# uses $HERE/missing-from-comment.sh\n",
			wantInErr: []string{"missing-from-comment.sh"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			export, lib := writeValidGenerateFixture(t)
			writeFile(t, filepath.Join(lib, "a.sh"), tc.script)
			files, err := Generate(export, lib, validGenerateTable())
			if err == nil {
				t.Fatal("Generate succeeded, want an error")
			}
			for _, want := range tc.wantInErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err.Error(), want)
				}
			}
			if len(files) != 0 {
				t.Fatalf("Generate returned %d files with an error, want nothing", len(files))
			}
		})
	}
}
