package apiparity_test

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/arbitron/arbitron/adapter/arbcli"
)

const (
	releaseNotesPath  = "../../docs/reference/mcp-response-changes.md"
	compatBeginMarker = "<!-- BEGIN GENERATED: compat-rules -->"
	compatEndMarker   = "<!-- END GENERATED: compat-rules -->"
)

// kindLabels renders each frozen rule kind; an unknown kind is an error so a
// new kind cannot be published without wording.
var kindLabels = map[string]string{
	apiparity.KindRemovedKey:      "removed key",
	apiparity.KindRenamedKey:      "renamed key",
	apiparity.KindChangedValue:    "changed value",
	apiparity.KindChangedEnvelope: "changed envelope",
}

// allToolsLabel is the Tool cell of an apiparity.AllTools ("*") rule.
const allToolsLabel = "all tools"

// toolCell renders a rule's tool; AllTools rules read "all tools".
func toolCell(tool string) string {
	if tool == apiparity.AllTools {
		return allToolsLabel
	}
	return "`" + tool + "`"
}

// removedToolReplacements names the arb command that replaces each removed
// MCP tool. Every name in RemovedTools() must have one.
var removedToolReplacements = map[string]string{
	"instance_subscribe":   "`arb instance watch <instance-id>` (add `--subtree` for spawned children)",
	"instance_unsubscribe": "stop `arb instance watch` (Ctrl-C); the run continues on the server",
	"system_subscribe":     "`arb system watch`",
	"system_unsubscribe":   "stop `arb system watch` (Ctrl-C)",
}

// mdCell makes s safe inside a Markdown table cell.
func mdCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.TrimSpace(s)
}

// mdCode wraps s in a code span, widening the fence when s contains backticks.
func mdCode(s string) string {
	s = mdCell(s)
	if s == "" {
		return "—"
	}
	fence := "`"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	if strings.Contains(s, "`") {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}

// argName is the last segment of an args.* path (args.rules[].version_groups
// → version_groups).
func argName(path string) string {
	name := path[strings.LastIndex(path, ".")+1:]
	return strings.TrimSuffix(name, "[]")
}

// mcpArgFromCommands reports whether name is a current top-level MCP argument
// of tool, per the arb command table the parity guard keeps equal to the MCP
// schemas.
func mcpArgFromCommands(tool, name string) bool {
	for _, c := range arbcli.CommandTable() {
		if c.Tool != tool {
			continue
		}
		for _, a := range c.Args {
			if a.Name == name {
				return true
			}
		}
	}
	return false
}

// renderCompatBlock renders the generated table. mcpArg reports whether a name
// is a current MCP argument of a tool; an args.* rule whose new name is not is
// a REST-only spelling difference, not an MCP rename.
func renderCompatBlock(rules []apiparity.CompatRule, removed []string, mcpArg func(tool, name string) bool) (string, error) {
	sorted := append([]apiparity.CompatRule(nil), rules...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if (a.Tool == apiparity.AllTools) != (b.Tool == apiparity.AllTools) {
			return a.Tool == apiparity.AllTools // all-tools rules first
		}
		if a.Tool != b.Tool {
			return a.Tool < b.Tool
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Kind < b.Kind
	})
	var b strings.Builder
	b.WriteString(compatBeginMarker + "\n")
	b.WriteString("<!-- Generated from adapter/apiparity/compat_rules.json and removed_tools.json by\n")
	b.WriteString("     ARB_UPDATE_RELEASE_NOTES=1 go test ./adapter/apiparity -run TestReleaseNotesCoverCompatRules\n")
	b.WriteString("     Do not edit by hand. -->\n\n")
	b.WriteString("### Per-tool response changes\n\n")
	b.WriteString("| Tool | Change | Old path | New shape | Note |\n")
	b.WriteString("|---|---|---|---|---|\n")
	for _, r := range sorted {
		label, ok := kindLabels[r.Kind]
		if !ok {
			return "", fmt.Errorf("compat rule for %s has unknown kind %q", r.Tool, r.Kind)
		}
		note := strings.ReplaceAll(mdCell(r.Note), "`", "&#96;")
		if strings.HasPrefix(r.Path, "args.") && (mcpArg == nil || !mcpArg(r.Tool, argName(r.Replacement))) {
			label = "REST name only"
			restOnly := fmt.Sprintf("MCP argument unchanged: keep %s; REST spells it %s", argName(r.Path), argName(r.Replacement))
			if note == "" {
				note = restOnly
			} else {
				note = restOnly + ". " + note
			}
		}
		if note == "" {
			note = "—"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", toolCell(r.Tool), label, mdCode(r.Path), mdCode(r.Replacement), note)
	}
	names := append([]string(nil), removed...)
	sort.Strings(names)
	b.WriteString("\n### Removed tools\n\n")
	b.WriteString("| Tool | Use instead |\n")
	b.WriteString("|---|---|\n")
	for _, name := range names {
		repl, ok := removedToolReplacements[name]
		if !ok {
			return "", fmt.Errorf("removed tool %q has no documented replacement", name)
		}
		fmt.Fprintf(&b, "| `%s` | %s |\n", name, repl)
	}
	b.WriteString("\n" + compatEndMarker)
	return b.String(), nil
}

func TestRenderCompatBlock_EscapesAndSorts(t *testing.T) {
	got, err := renderCompatBlock([]apiparity.CompatRule{
		{Tool: "zeta_tool", Kind: "renamed_key", Path: "a|b", Replacement: "aB", Note: "line one\r\nline two | `detail`"},
		{Tool: "alpha_tool", Kind: "removed_key", Path: "Weird`Key"},
		{Tool: apiparity.AllTools, Kind: apiparity.KindChangedEnvelope, Path: "$", Note: "tool errors"},
	}, []string{"system_subscribe", "instance_subscribe"}, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	alpha := strings.Index(got, "| `alpha_tool` |")
	zeta := strings.Index(got, "| `zeta_tool` |")
	all := strings.Index(got, "| all tools |")
	if alpha < 0 || zeta < 0 || all < 0 || all > alpha || alpha > zeta {
		t.Fatalf("rules not sorted (all-tools first, then by tool):\n%s", got)
	}
	if strings.Contains(got, "`*`") {
		t.Errorf("the AllTools rule must render as %q, not as a literal tool:\n%s", allToolsLabel, got)
	}
	for _, want := range []string{
		"| `zeta_tool` | renamed key | `a\\|b` | `aB` | line one line two \\| &#96;detail&#96; |",
		"| `alpha_tool` | removed key | `` Weird`Key `` | — | — |",
		"| all tools | changed envelope | `$` | — | tool errors |",
		"| `instance_subscribe` | `arb instance watch <instance-id>`",
		"| `system_subscribe` | `arb system watch` |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered block lacks %q:\n%s", want, got)
		}
	}
	if !strings.HasPrefix(got, compatBeginMarker) || !strings.HasSuffix(got, compatEndMarker) {
		t.Errorf("block must be delimited by the markers:\n%s", got)
	}
}

// An args.* rule records an MCP argument whose REST body name differs. Unless
// the new name is now the MCP argument, MCP callers must keep the old name, so
// the row must not read as an MCP rename.
func TestRenderCompatBlock_RequestRowsSayWhetherMCPChanged(t *testing.T) {
	mcpArg := func(tool, name string) bool { return tool == "settings_tool" && name == "newName" }
	got, err := renderCompatBlock([]apiparity.CompatRule{
		{Tool: "profile_tool", Kind: "renamed_key", Path: "args.connection_ref", Replacement: "args.connectionRef"},
		{Tool: "settings_tool", Kind: "renamed_key", Path: "args.old_name", Replacement: "args.newName"},
	}, nil, mcpArg)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	for _, want := range []string{
		"| `profile_tool` | REST name only | `args.connection_ref` | `args.connectionRef` | MCP argument unchanged: keep connection_ref; REST spells it connectionRef |",
		"| `settings_tool` | renamed key | `args.old_name` | `args.newName` | — |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered block lacks %q:\n%s", want, got)
		}
	}
}

func TestRenderCompatBlock_RejectsUnknownKindAndRemovedTool(t *testing.T) {
	if _, err := renderCompatBlock([]apiparity.CompatRule{{Tool: "x", Kind: "reshaped", Path: "p"}}, nil, nil); err == nil {
		t.Error("an unknown rule kind must not render")
	}
	if _, err := renderCompatBlock(nil, []string{"made_up_tool"}, nil); err == nil {
		t.Error("a removed tool without a replacement must not render")
	}
}

// These contracts are pinned to the existing real-root fixtures, not inferred
// from the generated table. See the evidence recorded in phase 5 task 9.
var narrativeContracts = []struct {
	name string
	text string
}{
	{"priority", "invalid trigger priority returns 400 `BAD_REQUEST`"},
	{"notification identity", "notification reads without identity fail closed"},
	{"catalog redaction", "credential-bearing settings `catalogUrl` is redacted on REST, MCP and the dashboard"},
	{"token surfaces", "Token tools remain retained on MCP/REST and token creation returns its one-time plaintext there"},
	{"token CLI exclusion", "`arb` has no token-management command and never prints a token"},
	{"list cap", "With no `limit`, it returns up to **500** rows (previously 50)"},
	{"dismissed runs", "Runs the caller has **dismissed** in the dashboard are omitted"},
	{"file content", "Read the text from `content`."},
	{"file writes", "`{\"status\": \"written\"}`, the REST result; it no longer echoes `name`, `path` or `scope`."},
	{"file deletes", "`{\"status\": \"deleted\", \"name\", \"path\"}` (plus `\"scope\"` for `@lib`)"},
	{"error envelope", "{\"error\":{\"code\":\"NOT_FOUND\",\"message\":\"instance not found\"}}"},
	{"sanitized failures", "{\"error\":{\"code\":\"INTERNAL_ERROR\",\"message\":\"internal server error\"}}"},
	{"exact turn reply", "returns the **completed turn result** captured for that exact turn"},
	{"turn failure", "A turn that fails is a coded tool error"},
	{"connection arguments", "Connection MCP arguments remain `api_key` and `base_url`; do not rename them."},
	{"settings arguments", "`catalog_url` → `catalogUrl`, `teams_webhook_url` → `teamsWebhookUrl`. The old names are rejected with `BAD_REQUEST`."},
	{"empty renamed values", "REST and the shared shapes omit empty values on renamed keys."},
	{"unscanned wildcard", "Wildcard rules without a matchable token are listed in `unscanned_rules` on the stderr coverage line; they do not produce findings."},
}

func normalizeNarrative(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

var tokenCommandPattern = regexp.MustCompile(`\barb\s+token\b`)

func validateReleaseNarrative(outside string) error {
	text := normalizeNarrative(outside)
	for _, contract := range narrativeContracts {
		if !strings.Contains(text, normalizeNarrative(contract.text)) {
			return fmt.Errorf("release notes lack the required %s narrative", contract.name)
		}
	}
	if tokenCommandPattern.MatchString(text) {
		return fmt.Errorf("release notes advertise a nonexistent token-management command")
	}
	return nil
}

func TestReleaseNotesNarrativeRejectsMisleadingClaims(t *testing.T) {
	// A compact approved narrative lets the negative controls run even before
	// the document exists. The coverage test separately validates the real file.
	var approved strings.Builder
	for _, contract := range narrativeContracts {
		approved.WriteString(contract.text + "\n")
	}
	good := approved.String()
	if err := validateReleaseNarrative(good); err != nil {
		t.Fatalf("approved narrative: %v", err)
	}
	for _, contract := range narrativeContracts {
		t.Run(contract.name, func(t *testing.T) {
			bad := strings.Replace(good, contract.text, "This claim was removed.", 1)
			if err := validateReleaseNarrative(bad); err == nil {
				t.Fatal("accepted narrative without required contract")
			}
		})
	}
	t.Run("misleading token CLI claim", func(t *testing.T) {
		if err := validateReleaseNarrative(good + "\nUse `arb token create` to print a new token."); err == nil {
			t.Fatal("accepted a nonexistent token-management command")
		}
	})
}

func TestReleaseNotesCoverCompatRules(t *testing.T) {
	raw, err := os.ReadFile(releaseNotesPath)
	if err != nil {
		t.Fatalf("read %s: %v (the phase-5 MCP release notes are missing)", releaseNotesPath, err)
	}
	doc := string(raw)
	rules := apiparity.CompatibilityRules()
	removed := apiparity.RemovedTools()
	if len(rules) == 0 || len(removed) == 0 {
		t.Fatalf("frozen rule data is empty: %d compat rules, %d removed tools", len(rules), len(removed))
	}
	want, err := renderCompatBlock(rules, removed, mcpArgFromCommands)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	begin := strings.Index(doc, compatBeginMarker)
	end := strings.Index(doc, compatEndMarker)
	if begin < 0 || end < begin || strings.Count(doc, compatBeginMarker) != 1 || strings.Count(doc, compatEndMarker) != 1 {
		t.Fatalf("%s must contain exactly one %q … %q block", releaseNotesPath, compatBeginMarker, compatEndMarker)
	}
	got := doc[begin : end+len(compatEndMarker)]
	if got != want {
		if os.Getenv("ARB_UPDATE_RELEASE_NOTES") == "1" {
			updated := doc[:begin] + want + doc[end+len(compatEndMarker):]
			if err := os.WriteFile(releaseNotesPath, []byte(updated), 0o644); err != nil {
				t.Fatalf("write %s: %v", releaseNotesPath, err)
			}
			t.Logf("regenerated the compat-rules block in %s", releaseNotesPath)
			doc = updated
		} else {
			t.Fatalf("the generated compat-rules block in %s is stale; run:\n  ARB_UPDATE_RELEASE_NOTES=1 go test ./adapter/apiparity -run TestReleaseNotesCoverCompatRules", releaseNotesPath)
		}
	}

	for _, r := range rules {
		if r.Tool == apiparity.AllTools {
			// Rendered as "all tools" by toolCell; the error-envelope section
			// below explains it.
			if !strings.Contains(doc, "| "+allToolsLabel+" |") {
				t.Errorf("release notes do not render the all-tools rule at %s", r.Path)
			}
			continue
		}
		if !strings.Contains(doc, "`"+r.Tool+"`") {
			t.Errorf("release notes do not mention compat-rule tool %q", r.Tool)
		}
	}
	for _, name := range removed {
		if !strings.Contains(doc, "`"+name+"`") {
			t.Errorf("release notes do not mention removed tool %q", name)
		}
	}

	begin = strings.Index(doc, compatBeginMarker)
	end = strings.Index(doc, compatEndMarker)
	outside := doc[:begin] + doc[end+len(compatEndMarker):]
	if err := validateReleaseNarrative(outside); err != nil {
		t.Error(err)
	}
	for _, phrase := range []string{
		`"error":{"code"`,
		"`interactive_send_message`",
		"`catalogUrl`",
		"`teamsWebhookUrl`",
		"`arb workflow check-refs`",
		"`arb instance watch`",
		"`arb system watch`",
	} {
		if !strings.Contains(outside, phrase) {
			t.Errorf("the hand-written sections of the release notes must explain %s", phrase)
		}
	}
}
