package samples_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/variable"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/arbitron/arbitron/internal/arbgen"
)

const (
	arbExportDir = "../docs/state/orchestrator/arbitron-export"
	arbLibDir    = "../scripts/arb/lib"
	arbTablePath = "../internal/arbgen/table.json"
)

var arbWorkflowNames = []string{"ARB-baseline", "ARB-docfix", "ARB-fix", "ARB-gate-smoke"}

// TestARBSamples_Root is the slice root test. It drives arbgen.Generate over
// the orchestrator export and scripts/arb/lib and checks the generated
// samples/ARB-* and samples/_lib/arb tree against the live source.
func TestARBSamples_Root(t *testing.T) {
	table, err := arbgen.LoadTable(arbTablePath)
	if err != nil {
		t.Fatalf("load table: %v", err)
	}

	t.Run("drift", func(t *testing.T) {
		generated, err := arbgen.Generate(arbExportDir, arbLibDir, table)
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		disk := map[string][]byte{}
		for _, wf := range arbWorkflowNames {
			collectDiskFiles(t, wf, disk)
		}
		collectDiskFiles(t, filepath.Join("_lib", "arb"), disk)
		for rel, want := range generated {
			got, ok := disk[rel]
			if !ok {
				t.Errorf("%s: missing from disk; run make arb-samples", filepath.ToSlash(rel))
				continue
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s: differs from generated output; run make arb-samples", filepath.ToSlash(rel))
			}
		}
		for rel := range disk {
			if _, ok := generated[rel]; !ok {
				t.Errorf("%s: extra file not generated; run make arb-samples", filepath.ToSlash(rel))
			}
		}
	})

	t.Run("every literal accounted for", func(t *testing.T) {
		for _, wf := range table.Workflows {
			for _, entry := range table.Literals[wf] {
				if entry.Action == "keep" {
					t.Logf("%s: keep %s %s (%q): %s", wf, entry.Node, entry.Pointer, entry.Live, entry.Reason)
				} else {
					t.Logf("%s: map %s %s (%q) -> role %s family %s", wf, entry.Node, entry.Pointer, entry.Live, entry.Role, table.RoleFamilies[entry.Role].Family)
				}
			}
		}
		if _, err := arbgen.Generate(arbExportDir, arbLibDir, table); err != nil {
			t.Fatalf("Generate reported an unlisted literal or other table error: %v", err)
		}
	})

	t.Run("generated family values", func(t *testing.T) {
		wantDoerFamily := map[string][]string{
			"ARB-docfix": {"setup"},
			"ARB-fix":    {"setup", "pre-repro", "pre-fix", "pre-repro-rescue", "pre-fix-rescue"},
		}
		for _, wfName := range table.Workflows {
			wf := readBundledWorkflow(t, wfName)
			var found []string
			for _, n := range wf.Nodes {
				if n.Type != workflow.NodeTypeTransform {
					continue
				}
				for _, op := range n.Config.Operations {
					if op.Variable == "doer_family" && op.Operation == "set" {
						found = append(found, n.ID)
						if fmt.Sprint(op.Value) != "claude" {
							t.Errorf("%s node %s sets doer_family = %v, want claude (read from generated workflow.json)", wfName, n.ID, op.Value)
						}
					}
				}
			}
			sort.Strings(found)
			want := append([]string(nil), wantDoerFamily[wfName]...)
			sort.Strings(want)
			if len(want) == 0 && len(found) == 0 {
				continue
			}
			if !reflect.DeepEqual(found, want) {
				t.Errorf("%s doer_family set nodes = %v, want %v", wfName, found, want)
			}
		}
		fix := readBundledWorkflow(t, "ARB-fix")
		recordJudge := nodeByID(fix, "record-judge")
		foundJudgeFamily := false
		for i := 0; i+1 < len(recordJudge.Config.Args); i++ {
			if recordJudge.Config.Args[i] == "--judge-family" {
				foundJudgeFamily = true
				if recordJudge.Config.Args[i+1] != "gpt" {
					t.Errorf("record-judge --judge-family = %q, want gpt", recordJudge.Config.Args[i+1])
				}
			}
		}
		if !foundJudgeFamily {
			t.Error("ARB-fix record-judge args do not carry --judge-family")
		}
	})

	t.Run("role profiles", func(t *testing.T) {
		roles := map[string]bool{}
		for _, role := range table.Roles {
			roles[role] = true
		}
		for _, wfName := range table.Workflows {
			wf := readBundledWorkflow(t, wfName)
			for _, n := range wf.Nodes {
				alias := n.Config.ModelProfile
				if alias == "" {
					continue
				}
				if strings.HasPrefix(alias, "ARB-") {
					t.Errorf("%s node %s names live profile %q", wfName, n.ID, alias)
				}
				if !roles[alias] {
					t.Errorf("%s node %s model_profile %q is not a role in the table", wfName, n.ID, alias)
				}
			}
		}
	})

	t.Run("routes", func(t *testing.T) {
		exportFix := readExportWorkflow(t, "ARB-fix")
		bundledFix := readBundledWorkflow(t, "ARB-fix")
		if got := nodeByID(exportFix, "pick-judge2").Config.DefaultOutput; got != "sonnet" {
			t.Errorf("export pick-judge2 defaultOutput = %q, want sonnet", got)
		}
		if got := nodeByID(exportFix, "elig-rescue").Config.Conditions[0].Output; got != "block" {
			t.Errorf("export elig-rescue condition 0 output = %q, want block", got)
		}
		if got := nodeByID(bundledFix, "pick-judge2").Config.DefaultOutput; got != "none" {
			t.Errorf("bundled pick-judge2 defaultOutput = %q, want none", got)
		}
		if got := nodeByID(bundledFix, "elig-rescue").Config.Conditions[0].Output; got != "ok" {
			t.Errorf("bundled elig-rescue condition 0 output = %q, want ok", got)
		}
		for _, wfName := range table.Workflows {
			export := readExportWorkflow(t, wfName)
			bundled := readBundledWorkflow(t, wfName)
			exportNodes := map[string]workflow.Node{}
			for _, n := range export.Nodes {
				exportNodes[n.ID] = n
			}
			for _, n := range bundled.Nodes {
				if n.Type != workflow.NodeTypeConditional {
					continue
				}
				if wfName == "ARB-fix" && (n.ID == "pick-judge2" || n.ID == "elig-rescue") {
					continue
				}
				exp, ok := exportNodes[n.ID]
				if !ok {
					t.Errorf("%s: bundled has conditional %s absent from export", wfName, n.ID)
					continue
				}
				if !reflect.DeepEqual(n.Config.Conditions, exp.Config.Conditions) || n.Config.DefaultOutput != exp.Config.DefaultOutput {
					t.Errorf("%s node %s conditional differs from export:\nexport: %+v\nbundled: %+v", wfName, n.ID, exp.Config.Conditions, n.Config.Conditions)
				}
			}
		}
	})

	t.Run("executed R3 route", func(t *testing.T) {
		fix := readBundledWorkflow(t, "ARB-fix")
		histories := []struct {
			name    string
			rescued string
			unknown bool
		}{
			{"fresh", "no", false},
			{"rescued", "yes", false},
			{"unknown", "no", true},
		}
		reviews := []struct {
			name       string
			verdict    string
			mustFix    int
			overBudget bool
		}{
			{"approve", "approve", 0, false},
			{"changes-within-budget", "changes", 3, false},
			{"changes-over-budget", "changes", 4, true},
		}
		for _, h := range histories {
			for _, r := range reviews {
				for _, judgeRequired := range []bool{false, true} {
					name := fmt.Sprintf("%s/%s/judge=%v", h.name, r.name, judgeRequired)
					t.Run(name, func(t *testing.T) {
						visited, terminal, outcome := walkARBFixRoute(t, fix, h.rescued, h.unknown, r.verdict, r.mustFix, judgeRequired)
						if !containsString(visited, "review") {
							t.Errorf("visited %v, did not visit review", visited)
						}
						if containsString(visited, "review2-sonnet") {
							t.Errorf("visited %v, must never visit review2-sonnet", visited)
						}
						if judgeRequired {
							for _, want := range []string{"tamper-judge", "read-tamper", "record-judge", "judge-ok", "review-start", "review"} {
								if !containsString(visited, want) {
									t.Errorf("visited %v, missing %s", visited, want)
								}
							}
							if indexOfString(visited, "review-start") > indexOfString(visited, "review") {
								t.Errorf("visited %v, review-start must be before review", visited)
							}
						}
						if r.overBudget {
							if containsString(visited, "is-r3") {
								t.Errorf("over-budget walk visited is-r3: %v", visited)
							}
							if terminal != "end-promote" {
								t.Errorf("over-budget terminal = %q, want end-promote (visited %v)", terminal, visited)
							}
							if outcome != "promote_to_slice" {
								t.Errorf("over-budget outcome = %q, want promote_to_slice", outcome)
							}
							return
						}
						if terminal != "end-no-judge2" {
							t.Errorf("terminal = %q, want end-no-judge2 (visited %v)", terminal, visited)
						}
						if outcome != "blocked_no_panel" {
							t.Errorf("outcome = %q, want blocked_no_panel", outcome)
						}
					})
				}
			}
		}
	})

	t.Run("export preserved", func(t *testing.T) {
		for _, wfName := range table.Workflows {
			exportRaw, err := os.ReadFile(filepath.Join(arbExportDir, wfName, "workflow.json"))
			if err != nil {
				t.Fatal(err)
			}
			bundledRaw, err := os.ReadFile(filepath.Join(wfName, "workflow.json"))
			if err != nil {
				t.Fatal(err)
			}
			var exportTree, bundledTree any
			if err := json.Unmarshal(exportRaw, &exportTree); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(bundledRaw, &bundledTree); err != nil {
				t.Fatal(err)
			}
			allowed := allowedDiffPaths(t, wfName, exportTree, table)
			diffJSONTrees(t, "", exportTree, bundledTree, allowed)

			err = filepath.WalkDir(filepath.Join(arbExportDir, wfName), func(path string, d os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if d.IsDir() {
					return nil
				}
				rel, err := filepath.Rel(filepath.Join(arbExportDir, wfName), path)
				if err != nil {
					return err
				}
				if filepath.ToSlash(rel) == "workflow.json" {
					return nil
				}
				want, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				got, err := os.ReadFile(filepath.Join(wfName, rel))
				if err != nil {
					t.Errorf("%s/%s: missing from bundled sample: %v", wfName, filepath.ToSlash(rel), err)
					return nil
				}
				if !bytes.Equal(got, want) {
					t.Errorf("%s/%s: bytes differ from export", wfName, filepath.ToSlash(rel))
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}

		libRoot := filepath.Join("_lib", "arb")
		err := filepath.WalkDir(libRoot, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(libRoot, path)
			if err != nil {
				return err
			}
			got, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			want, err := os.ReadFile(filepath.Join(arbLibDir, rel))
			if err != nil {
				t.Errorf("samples/%s: missing source file %s: %v", filepath.ToSlash(filepath.Join(libRoot, rel)), filepath.ToSlash(filepath.Join(arbLibDir, rel)), err)
				return nil
			}
			if !bytes.Equal(got, want) {
				t.Errorf("samples/%s: bytes differ from %s", filepath.ToSlash(filepath.Join(libRoot, rel)), filepath.ToSlash(filepath.Join(arbLibDir, rel)))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("lib closure", func(t *testing.T) {
		want := map[string]string{
			"finalize-pr.sh":    "ARB-fix finalize scriptFile @lib/arb/finalize-pr.sh",
			"gates.sh":          "ARB-fix/ARB-baseline/ARB-gate-smoke scriptFile @lib/arb/gates.sh",
			"halt-check.sh":     "ARB-fix halt-check scriptFile @lib/arb/halt-check.sh",
			"init.sh":           "ARB-fix/ARB-baseline/ARB-docfix/ARB-gate-smoke scriptFile @lib/arb/init.sh",
			"judge-verdict.sh":  "ARB-fix/ARB-docfix judge-verdict scriptFile @lib/arb/judge-verdict.sh",
			"mark.sh":           "ARB-fix mark scriptFile @lib/arb/mark.sh",
			"preamble.md":       "ARB-fix/ARB-docfix prompt files start with {{include:@lib/arb/preamble.md}}",
			"repro-check.sh":    "ARB-fix repro-check scriptFile @lib/arb/repro-check.sh",
			"slice-check.sh":    "ARB-fix slice-check scriptFile @lib/arb/slice-check.sh",
			"docs-check.sh":     "ARB-docfix docs-check scriptFile @lib/arb/docs-check.sh",
			"review-export.sh":  "ARB-docfix review-export scriptFile @lib/arb/review-export.sh",
			"trust.sh":          `. "$HERE/trust.sh" in init.sh, gates.sh, slice-check.sh, repro-check.sh, finalize-pr.sh, docs-check.sh, review-export.sh, tamper-gate.sh`,
			"risk.sh":           `sh "$HERE/risk.sh" in gates.sh, slice-check.sh, finalize-pr.sh`,
			"tamper-gate.sh":    `sh "$HERE/tamper-gate.sh" in gates.sh`,
			"gate-container.sh": `RUNNER="$HERE/gate-container.sh" in gates.sh`,
			"gate-reaper.sh":    `sh "$HERE/gate-reaper.sh" in gates.sh`,
			"shell-suites.sh":   `sh "$HERE/shell-suites.sh" in gates.sh`,
			"gate-seccomp.json": `SECCOMP="$HERE/gate-seccomp.json" in gate-container.sh`,
		}
		got := map[string]bool{}
		err := filepath.WalkDir(filepath.Join("_lib", "arb"), func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				if os.IsNotExist(walkErr) {
					return nil
				}
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(filepath.Join("_lib", "arb"), path)
			if err != nil {
				return err
			}
			got[filepath.ToSlash(rel)] = true
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for rel, reachedBy := range want {
			if !got[rel] {
				t.Errorf("samples/_lib/arb/%s missing (reached by %s)", rel, reachedBy)
			}
			delete(got, rel)
		}
		for rel := range got {
			t.Errorf("samples/_lib/arb/%s is not in the expected closure; add it with the line that reaches it", rel)
		}
	})

	t.Run("descriptions and labels", func(t *testing.T) {
		for _, wfName := range table.Workflows {
			bundled := readBundledWorkflow(t, wfName)
			wantDesc := table.Descriptions[wfName].Bundled
			if bundled.Description != wantDesc {
				t.Errorf("%s bundled description = %q, want table bundled text %q", wfName, bundled.Description, wantDesc)
			}
			export := readExportWorkflow(t, wfName)
			if export.Description != table.Descriptions[wfName].Live {
				t.Errorf("%s export description changed: %q != table live %q", wfName, export.Description, table.Descriptions[wfName].Live)
			}
			for _, entry := range table.Labels[wfName] {
				if got := nodeField(t, export, entry.Node, entry.Field); got != entry.Live {
					t.Errorf("%s export node %s %s = %q, want live %q", wfName, entry.Node, entry.Field, got, entry.Live)
				}
				if got := nodeField(t, bundled, entry.Node, entry.Field); got != entry.Bundled {
					t.Errorf("%s bundled node %s %s = %q, want %q", wfName, entry.Node, entry.Field, got, entry.Bundled)
				}
			}
			isR3 := strings.ToLower(nodeByID(bundled, "is-r3").Label)
			if wfName == "ARB-fix" {
				if strings.Contains(isR3, "before routing") || !strings.Contains(isR3, "no second judge") {
					t.Errorf("ARB-fix is-r3 label must not seat a second judge: %q", nodeByID(bundled, "is-r3").Label)
				}
			}
			forbidden := []string{"deepseek", "glm", "sonnet"}
			for alias := range table.Roles {
				forbidden = append(forbidden, alias)
			}
			checkText := func(where, text string) {
				lower := strings.ToLower(text)
				for _, word := range forbidden {
					if strings.Contains(lower, strings.ToLower(word)) {
						t.Errorf("%s mentions forbidden %q: %q", where, word, text)
					}
				}
			}
			checkText(wfName+" description", bundled.Description)
			for _, n := range bundled.Nodes {
				checkText(fmt.Sprintf("%s node %s label", wfName, n.ID), n.Label)
				checkText(fmt.Sprintf("%s node %s description", wfName, n.ID), n.Description)
			}
		}
	})

	t.Run("table errors", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*arbgen.Table)
		}{
			{"profile removed", func(tbl *arbgen.Table) {
				delete(tbl.Roles, "ARB-LR-doer")
			}},
			{"literal entry removed", func(tbl *arbgen.Table) {
				entries := tbl.Literals["ARB-fix"]
				tbl.Literals["ARB-fix"] = append(entries[:0:0], entries[1:]...)
			}},
			{"literal pointer wrong", func(tbl *arbgen.Table) {
				tbl.Literals["ARB-fix"][0].Pointer = "/config/operations/1/value"
			}},
			{"route live mismatch", func(tbl *arbgen.Table) {
				tbl.Routes["ARB-fix"][0].Live = "does-not-match"
			}},
			{"description live mismatch", func(tbl *arbgen.Table) {
				entry := tbl.Descriptions["ARB-fix"]
				entry.Live = "does-not-match"
				tbl.Descriptions["ARB-fix"] = entry
			}},
			{"label live mismatch", func(tbl *arbgen.Table) {
				tbl.Labels["ARB-fix"][0].Live = "does-not-match"
			}},
			{"descriptions entry removed", func(tbl *arbgen.Table) {
				delete(tbl.Descriptions, "ARB-fix")
			}},
			{"literal action unknown", func(tbl *arbgen.Table) {
				tbl.Literals["ARB-fix"][0].Action = "rename"
			}},
			{"label field unknown", func(tbl *arbgen.Table) {
				tbl.Labels["ARB-fix"][0].Field = "title"
			}},
			{"route condition index out of range", func(tbl *arbgen.Table) {
				idx := 99
				tbl.Routes["ARB-fix"][1].Condition = &idx
			}},
			{"role family removed", func(tbl *arbgen.Table) {
				delete(tbl.RoleFamilies, "judge")
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				clone := cloneTable(t, table)
				tc.mutate(&clone)
				files, err := arbgen.Generate(arbExportDir, arbLibDir, clone)
				if err == nil {
					t.Fatalf("Generate succeeded, want error")
				}
				if len(files) != 0 {
					t.Fatalf("Generate returned %d files with error, want nothing", len(files))
				}
			})
		}
	})

	t.Run("ARB-fix PROFILES.md R3 note", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("ARB-fix", "PROFILES.md"))
		if err != nil {
			t.Fatalf("read bundled ARB-fix PROFILES.md: %v", err)
		}
		profiles := string(raw)
		for _, want := range []string{
			"two-family install",
			"R3 pass is reviewed by GPT",
			"within the fix budget then stops for a decision request",
			"over it promotes the fix to ARB-slice",
			"0141",
		} {
			if !strings.Contains(profiles, want) {
				t.Errorf("ARB-fix PROFILES.md missing R3 routing note text %q:\n%s", want, profiles)
			}
		}
		judgeRow := ""
		for _, line := range strings.Split(profiles, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "| judge |") {
				judgeRow = line
				break
			}
		}
		if judgeRow == "" {
			t.Errorf("ARB-fix PROFILES.md has no judge row:\n%s", profiles)
		} else {
			if !strings.Contains(judgeRow, "| review") || !strings.Contains(judgeRow, "tamper-judge") {
				t.Errorf("ARB-fix PROFILES.md judge row missing reachable users: %s", judgeRow)
			}
			if strings.Contains(judgeRow, "review2-sonnet") {
				t.Errorf("ARB-fix PROFILES.md judge row lists unreachable review2-sonnet as a user: %s", judgeRow)
			}
		}
		lastRow := strings.LastIndex(profiles, "|\n")
		noteAt := strings.Index(profiles, "two-family install")
		if lastRow >= 0 && noteAt >= 0 && noteAt < lastRow {
			t.Errorf("ARB-fix PROFILES.md R3 note must appear under the table:\n%s", profiles)
		}
	})
}

func collectDiskFiles(t *testing.T, root string, out map[string][]byte) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(".", path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func readBundledWorkflow(t *testing.T, name string) *workflow.Workflow {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(name, "workflow.json"))
	if err != nil {
		t.Fatalf("read bundled %s: %v", name, err)
	}
	var wf workflow.Workflow
	if err := json.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse bundled %s: %v", name, err)
	}
	return &wf
}

func readExportWorkflow(t *testing.T, name string) *workflow.Workflow {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(arbExportDir, name, "workflow.json"))
	if err != nil {
		t.Fatalf("read export %s: %v", name, err)
	}
	var wf workflow.Workflow
	if err := json.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse export %s: %v", name, err)
	}
	return &wf
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func indexOfString(list []string, want string) int {
	for i, s := range list {
		if s == want {
			return i
		}
	}
	return -1
}

func nodeField(t *testing.T, wf *workflow.Workflow, nodeID, field string) string {
	t.Helper()
	n := nodeByID(wf, nodeID)
	if n.ID == "" {
		t.Fatalf("%s has no node %s", wf.Name, nodeID)
	}
	switch field {
	case "label":
		return n.Label
	case "description":
		return n.Description
	default:
		t.Fatalf("unknown node text field %q", field)
		return ""
	}
}

func cloneTable(t *testing.T, tbl arbgen.Table) arbgen.Table {
	t.Helper()
	raw, err := json.Marshal(tbl)
	if err != nil {
		t.Fatal(err)
	}
	var out arbgen.Table
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func walkARBFixRoute(t *testing.T, wf *workflow.Workflow, rescued string, unknown bool, reviewVerdict string, mustFix int, judgeRequired bool) (visited []string, terminal, outcome string) {
	t.Helper()
	ctx := context.Background()
	vars := variable.NewStore()
	for k, v := range map[string]any{
		"fix_budget":   3,
		"review_round": 0,
		"feedback":     "",
		"doer_family":  "claude",
		"rescued":      rescued,
		"gates": map[string]any{
			"tier":           "R3",
			"judge_required": judgeRequired,
		},
	} {
		if err := vars.SetInput(k, v); err != nil {
			t.Fatal(err)
		}
	}
	vars.SetNodeOutput("read-review", map[string]any{
		"verdict":        reviewVerdict,
		"must_fix_count": mustFix,
	})
	vars.SetNodeOutput("record-judge", map[string]any{"verdict": "pass"})

	if unknown {
		hist := nodeByID(wf, "hist-unknown")
		if hist.ID == "" {
			t.Fatal("ARB-fix has no hist-unknown node")
		}
		if _, err := engine.NewTransformExecutor().Execute(ctx, hist, vars, wf.Name); err != nil {
			t.Fatalf("execute hist-unknown: %v", err)
		}
		visited = append(visited, "hist-unknown")
		got, ok := vars.Get("rescued")
		if !ok || fmt.Sprint(got) != "yes" {
			t.Fatalf("hist-unknown left rescued = %v (found %v), want yes", got, ok)
		}
	}

	outgoing := func(nodeID string) []workflow.Edge {
		var out []workflow.Edge
		for _, e := range wf.Edges {
			if e.Source == nodeID {
				out = append(out, e)
			}
		}
		return out
	}
	nextEdge := func(nodeID, port string) (workflow.Edge, bool) {
		for _, e := range outgoing(nodeID) {
			if port == "" {
				if e.Output == "" {
					return e, true
				}
				continue
			}
			if e.Output == port {
				return e, true
			}
		}
		return workflow.Edge{}, false
	}

	cur := "elig-tier"
	for steps := 0; steps < 100 && cur != ""; steps++ {
		n, ok := findNode(wf, cur)
		if !ok {
			t.Fatalf("walk reached unknown node %q", cur)
		}
		visited = append(visited, cur)
		switch n.Type {
		case workflow.NodeTypeConditional:
			res, err := engine.NewConditionalExecutor().Execute(ctx, n, vars, wf.Name)
			if err != nil {
				t.Fatalf("execute conditional %s: %v", cur, err)
			}
			edge, ok := nextEdge(cur, res.OutputPort)
			if !ok {
				t.Fatalf("conditional %s output %q has no outgoing edge", cur, res.OutputPort)
			}
			cur = edge.Target
		case workflow.NodeTypeTransform:
			if _, err := engine.NewTransformExecutor().Execute(ctx, n, vars, wf.Name); err != nil {
				t.Fatalf("execute transform %s: %v", cur, err)
			}
			edges := outgoing(cur)
			if len(edges) == 0 {
				terminal = cur
				got, ok := vars.Get("outcome")
				if !ok {
					t.Fatalf("terminal transform %s set no outcome", cur)
				}
				outcome = fmt.Sprint(got)
				return visited, terminal, outcome
			}
			edge, ok := nextEdge(cur, "")
			if !ok {
				t.Fatalf("transform %s has no single outgoing edge", cur)
			}
			cur = edge.Target
		default:
			edges := outgoing(cur)
			if len(edges) == 0 {
				terminal = cur
				return visited, terminal, ""
			}
			edge, ok := nextEdge(cur, "")
			if !ok {
				t.Fatalf("node %s has no single outgoing edge", cur)
			}
			cur = edge.Target
		}
	}
	t.Fatalf("walk did not terminate; visited %v", visited)
	return nil, "", ""
}

func allowedDiffPaths(t *testing.T, wfName string, exportTree any, table arbgen.Table) map[string]bool {
	t.Helper()
	allowed := map[string]bool{"/description": true}
	root, ok := exportTree.(map[string]any)
	if !ok {
		t.Fatalf("%s: export workflow is not an object", wfName)
	}
	nodes, _ := root["nodes"].([]any)
	nodeIndex := map[string]int{}
	for i, raw := range nodes {
		node, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := node["id"].(string)
		nodeIndex[id] = i
	}
	for id, i := range nodeIndex {
		base := "/nodes/" + strconv.Itoa(i)
		if _, ok := nodeIndex[id]; ok {
			// model_profile diffs are allowed only when the export alias maps
			// through the alias-to-role table.
			if n, ok := nodes[i].(map[string]any); ok {
				if cfg, ok := n["config"].(map[string]any); ok {
					if alias, ok := cfg["model_profile"].(string); ok {
						if _, known := table.Roles[alias]; known {
							allowed[base+"/config/model_profile"] = true
						}
					}
				}
			}
		}
		for _, entry := range table.Literals[wfName] {
			if entry.Node == id {
				allowed[base+entry.Pointer] = true
			}
		}
		for _, entry := range table.Labels[wfName] {
			if entry.Node == id {
				allowed[base+"/"+entry.Field] = true
			}
		}
	}
	for _, entry := range table.Routes[wfName] {
		i, ok := nodeIndex[entry.Node]
		if !ok {
			t.Fatalf("%s: route names unknown node %s", wfName, entry.Node)
		}
		base := "/nodes/" + strconv.Itoa(i) + "/config"
		switch entry.Field {
		case "defaultOutput":
			allowed[base+"/defaultOutput"] = true
		case "output":
			idx := 0
			if entry.Condition != nil {
				idx = *entry.Condition
			}
			allowed[base+"/conditions/"+strconv.Itoa(idx)+"/output"] = true
		default:
			t.Fatalf("%s: route has unknown field %q", wfName, entry.Field)
		}
	}
	return allowed
}

func diffJSONTrees(t *testing.T, path string, exportVal, bundledVal any, allowed map[string]bool) {
	t.Helper()
	switch e := exportVal.(type) {
	case map[string]any:
		b, ok := bundledVal.(map[string]any)
		if !ok {
			if !allowed[path] {
				t.Errorf("type differs at %s: export object vs bundled %T", path, bundledVal)
			}
			return
		}
		for k, ev := range e {
			bv, present := b[k]
			if !present {
				t.Errorf("key %s/%s missing from bundled", path, k)
				continue
			}
			diffJSONTrees(t, path+"/"+k, ev, bv, allowed)
		}
		for k := range b {
			if _, present := e[k]; !present {
				t.Errorf("bundled has extra key %s/%s", path, k)
			}
		}
	case []any:
		b, ok := bundledVal.([]any)
		if !ok {
			if !allowed[path] {
				t.Errorf("type differs at %s: export array vs bundled %T", path, bundledVal)
			}
			return
		}
		if len(e) != len(b) {
			t.Errorf("array length differs at %s: export %d vs bundled %d", path, len(e), len(b))
			return
		}
		for i := range e {
			diffJSONTrees(t, path+"/"+strconv.Itoa(i), e[i], b[i], allowed)
		}
	default:
		if !reflect.DeepEqual(exportVal, bundledVal) && !allowed[path] {
			t.Errorf("unexpected difference at %s: export=%v bundled=%v", path, exportVal, bundledVal)
		}
	}
}
