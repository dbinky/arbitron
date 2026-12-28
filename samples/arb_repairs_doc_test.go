package samples_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/arbitron/arbitron/adapter/arbcli"
)

// pluginSkillDocs returns every plugin skill document (paths relative to
// samples/, the test's working dir).
func pluginSkillDocs() []string {
	docs, err := filepath.Glob("../plugin/skills/*/SKILL.md")
	if err != nil {
		panic(err)
	}
	return docs
}

// repairedAgentDocs are the agent operating instructions and top-level docs
// repaired in phase 5 (paths relative to samples/, the test's working dir).
var repairedAgentDocs = append(pluginSkillDocs(),
	"../AGENTS.md",
	"../README.md",
)

// repairedProfileDocs had "MCP profile_create" recreate instructions.
var repairedProfileDocs = []string{
	"commit-review/PROFILES.md", "design/PROFILES.md", "harden/PROFILES.md",
	"ideate/PROFILES.md", "implement/PROFILES.md", "legacy-feature-pipeline/PROFILES.md",
	"plan/PROFILES.md", "pr-review/PROFILES.md", "ralph-loop/PROFILES.md", "spec/PROFILES.md",
}

// supersededSpecs described the subscribe tools as working.
var supersededSpecs = []string{
	"../docs/superpowers/specs/mcp-server-skills-design-phase-2.md",
	"../docs/superpowers/specs/mcp-server-skills-design-phase-3.md",
}

const releaseNotesLink = "../../reference/mcp-response-changes.md"

// removedToolHits returns the removed tool names content mentions. A
// harness-prefixed reference (mcp__arbitron__<name>) contains the bare name,
// so one substring check catches both forms.
func removedToolHits(content string, removed []string) []string {
	var hits []string
	for _, name := range removed {
		if strings.Contains(content, name) {
			hits = append(hits, name)
		}
	}
	sort.Strings(hits)
	return hits
}

var arbSpan = regexp.MustCompile("`arb ([^`]+)`")
var commandWord = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// arbCommandMentions returns, for each `arb …` code span, its leading
// command words (stopping at the first flag, placeholder or other argument).
func arbCommandMentions(content string) [][]string {
	var out [][]string
	for _, m := range arbSpan.FindAllStringSubmatch(content, -1) {
		var words []string
		for _, w := range strings.Fields(m[1]) {
			if !commandWord.MatchString(w) {
				break
			}
			words = append(words, w)
		}
		if len(words) > 0 {
			out = append(out, words)
		}
	}
	return out
}

// resolvesToCommand reports whether some command path is a prefix of words
// (the remaining words are positional arguments such as a workflow name).
func resolvesToCommand(words []string, paths [][]string) bool {
	for _, p := range paths {
		if len(p) == 0 || len(p) > len(words) {
			continue
		}
		match := true
		for i := range p {
			if p[i] != words[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func readDoc(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func TestRemovedToolHits_CatchesBareAndPrefixed(t *testing.T) {
	// Built at run time so this file never spells a removed name.
	name := "instance_" + "subscribe"
	other := "system_" + "unsubscribe"
	removed := []string{name, other}
	if got := removedToolHits("call `"+name+"` to stream", removed); len(got) != 1 || got[0] != name {
		t.Errorf("bare reference not caught: %v", got)
	}
	if got := removedToolHits("tools: mcp__arbitron__"+other, removed); len(got) != 1 || got[0] != other {
		t.Errorf("harness-prefixed reference not caught: %v", got)
	}
	if got := removedToolHits("use `arb instance watch`", removed); len(got) != 0 {
		t.Errorf("clean text flagged: %v", got)
	}
}

func TestNoRemovedToolReferencesInAgentDocs(t *testing.T) {
	removed := apiparity.RemovedTools()
	if len(removed) != 4 {
		t.Fatalf("expected the four frozen removed tools, got %v", removed)
	}
	var files []string
	for _, root := range []string{".", "../plugin"} {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			files = append(files, path)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	files = append(files, "../AGENTS.md", "../README.md")
	sort.Strings(files)
	for _, f := range files {
		if hits := removedToolHits(readDoc(t, f), removed); len(hits) > 0 {
			t.Errorf("%s references removed MCP tool(s) %v; point agents at `arb instance watch` / `arb system watch`", f, hits)
		}
	}
}

func TestRepairedAgentDocsIncludeEveryPluginSkill(t *testing.T) {
	globbed, err := filepath.Glob("../plugin/skills/*/SKILL.md")
	if err != nil {
		t.Fatalf("glob plugin skills: %v", err)
	}
	if len(globbed) == 0 {
		t.Fatal("no plugin skills found")
	}
	have := make(map[string]bool, len(repairedAgentDocs))
	for _, doc := range repairedAgentDocs {
		have[doc] = true
	}
	for _, want := range globbed {
		if !have[want] {
			t.Errorf("repairedAgentDocs is missing plugin skill %s; pluginSkillDocs() must list every plugin skill", want)
		}
	}
	for _, top := range []string{"../AGENTS.md", "../README.md"} {
		if !have[top] {
			t.Errorf("repairedAgentDocs is missing top-level doc %s", top)
		}
	}
}

func TestRepairedDocsUseRealArbCommands(t *testing.T) {
	var paths [][]string
	for _, c := range arbcli.CommandTable() {
		paths = append(paths, c.Path)
	}
	if len(paths) == 0 {
		t.Fatal("arbcli.CommandTable() is empty")
	}
	docs := append(append([]string(nil), repairedAgentDocs...), repairedProfileDocs...)
	for _, doc := range docs {
		mentions := arbCommandMentions(readDoc(t, doc))
		if len(mentions) == 0 {
			t.Errorf("%s mentions no arb command; agents and scripts default to arb", doc)
			continue
		}
		for _, words := range mentions {
			if !resolvesToCommand(words, paths) {
				t.Errorf("%s mentions `arb %s`, which is not a command in arbcli.CommandTable()", doc, strings.Join(words, " "))
			}
		}
	}
}

func TestSupersededNotesLinkReleaseNotes(t *testing.T) {
	for _, spec := range supersededSpecs {
		// The note sits right after the H1; look only at the first lines.
		lines := strings.SplitN(readDoc(t, spec), "\n", 12)
		head := strings.Join(lines[:min(11, len(lines))], "\n")
		if !strings.Contains(head, "**Superseded (arb CLI release):**") {
			t.Errorf("%s: missing the superseded note near the top", spec)
		}
		if !strings.Contains(head, "("+releaseNotesLink+")") {
			t.Errorf("%s: the superseded note must link %s", spec, releaseNotesLink)
		}
		target := filepath.Join(filepath.Dir(spec), releaseNotesLink)
		if _, err := os.Stat(target); err != nil {
			t.Errorf("%s: link target %s does not exist: %v", spec, target, err)
		}
	}
}
