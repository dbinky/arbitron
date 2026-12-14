package arbcli_test

import (
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const (
	rolloutRunbookPath = "../../docs/runbooks/arb-cli-rollout.md"
	prTemplatePath     = "../../.github/pull_request_template.md"
)

var addressPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"IPv4 address", regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)},
	{"IPv6 address", regexp.MustCompile(`(?i)\b(?:[0-9a-f]{1,4}:){2,7}[0-9a-f]{1,4}\b|(?:[0-9a-f]{1,4})?::[0-9a-f]{1,4}\b`)},
	{"host:port", regexp.MustCompile(`\b[A-Za-z0-9][A-Za-z0-9.-]*:\d{2,5}\b`)},
	{"domain name", regexp.MustCompile(`(?i)\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:com|net|org|io|internal|local|lan|corp|cloud|dev|ai|co|us|uk|de)\b`)},
	{"email address", regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`)},
}

var urlPattern = regexp.MustCompile("(?i)\\b(?:https?|wss?)://[^\\s)>\\]`\"']+")
var mentionPattern = regexp.MustCompile(`(?:^|[\s(])@([A-Za-z0-9][A-Za-z0-9-]*)`)
var allowedURLHosts = map[string]bool{"example.invalid": true}
var allowedMentions = map[string]bool{"lib": true}

func addressFindings(text string) []string {
	var out []string
	for _, p := range addressPatterns {
		for _, m := range p.re.FindAllString(text, -1) {
			out = append(out, p.name+": "+m)
		}
	}
	for _, m := range urlPattern.FindAllString(text, -1) {
		u, err := url.Parse(m)
		if err != nil || !allowedURLHosts[strings.ToLower(u.Hostname())] {
			out = append(out, "URL: "+m)
		}
	}
	for _, m := range mentionPattern.FindAllStringSubmatch(text, -1) {
		if !allowedMentions[m[1]] {
			out = append(out, "mention: @"+m[1])
		}
	}
	sort.Strings(out)
	return out
}

func readRolloutDoc(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (the arb CLI rollout docs are missing)", path, err)
	}
	return string(raw)
}

func TestAddressFindings_FlagsAddressesAndAllowsLabels(t *testing.T) {
	// Synthetic identifiers are assembled at runtime, never operator data.
	dirty := map[string]string{
		"IPv4":              "connect to " + "192.0.2" + ".10 first",
		"IPv6":              "or " + "2001:db8" + "::1",
		"IPv6 full":         "2001" + ":db8:0:0:0:0:0:1",
		"IPv6 loopback":     "bind " + "::" + "1",
		"host:port":         "build-host" + ":" + "8443",
		"localhost port":    "open local" + "host:" + "3000 now",
		"URL other host":    "see https://" + "build" + ".example/x",
		"malformed URL":     "https://example.invalid/%" + "zz",
		"websocket URL":     "wss://" + "runner" + "/stream",
		"internal domain":   "ssh arbitron-prod" + ".internal",
		"public domain":     "mirror at arbitron" + ".example" + ".com",
		"email":             "ask ops" + "@" + "example" + ".org",
		"mention":           "ping @" + "someone",
		"mention in parens": "(@" + "someone)",
	}
	for name, text := range dirty {
		if got := addressFindings(text); len(got) == 0 {
			t.Errorf("%s: %q not flagged", name, text)
		}
	}
	for _, text := range []string{
		"server A", "server B and server C", "`--server`", "`ARB_SERVER`", "`ARB_TOKEN`",
		"exit 5", "exit 0 with empty stdout", "`arb workflow check-refs`", "`arb instance watch <instance-id>`",
		"https://example.invalid/x", "`@lib`", "the @lib library",
		"docs/reference/mcp-response-changes.md", ".github/pull_request_template.md",
		"git log --grep='Split-Point: arb-cli' --format=%H -n 1",
		"| server A | before | 5 | local-mode admin | yes | 1 / 0 | 0 / 2 | 0 / 0 | repaired |",
		"Split-Point: arb-cli phase 1-4",
	} {
		if got := addressFindings(text); len(got) != 0 {
			t.Errorf("clean text %q flagged: %v", text, got)
		}
	}
}

func TestRolloutDocsContainNoAddresses(t *testing.T) {
	for _, path := range []string{rolloutRunbookPath, prTemplatePath} {
		if got := addressFindings(readRolloutDoc(t, path)); len(got) != 0 {
			t.Errorf("%s contains server or person identifiers: %v", path, got)
		}
	}
}

// These are normative obligations, not markers: each complete policy must
// survive in the document, including its preconditions and failure behavior.
var rolloutObligations = []string{
	"H1: keep the private server inventory (labels server A, server B, … mapped outside the repository); the scan identity on each local-mode server is the local-mode admin, whose visible scope is complete coverage (DEP-SCAN-SCOPE).",
	"H2: merge/deploy phases 1–4 and install the CLI.",
	"H3: run every before scan and record/triage the actual findings.",
	"H4: apply authorized loaded-content repairs; assess private shadowing and shared live reads; obtain owner decisions if behavior or permissions would change. Required production validation remains open until the actual repair is known.",
	"H5: merge/deploy phase 5 after all prerequisite gates are satisfied.",
	"H6: run every after scan and verify complete authorized scope and dispositions.",
	"H7: tag/publish and link or paste `docs/reference/mcp-response-changes.md` into the release body. The release workflow does not attach it automatically.",
}

var rolloutGatePolicies = []string{
	"The release is done on a server only when its After check is clean and every Before finding is repaired or dispositioned.",
	"Merge the phase-5 PR (the commits after the split point) only after every server's completed Before scan is recorded and its findings are repaired or reviewed as non-MCP references, with no unresolved owner decision.",
	"The server is done only on exit 0 with empty stdout and a scope report with `complete` true whose `workflows` list covers every workflow the identity can see (both `@lib` scopes are always read when the report is printed). Anything else is not a clean result:",
	"A scan that could not read a workflow or library file, skipped part of the scope or stopped early prints no scope report and is not a clean result, whatever else it printed.",
	"`--dispositions` retires only candidates; a confirmed finding can never be recorded away.",
	"Repair everything you can **before** phase 5 deploys, through the normal update paths:",
	"Never edit the database or the workspace directory on the server.",
	"A candidate you cannot classify is not a disposition: Escalate to the owner;",
	"The server is clean only when that run exits 0 with empty stdout and its `checkRefs` report shows `dispositioned` equal to the number of entries you recorded.",
	"a clean After row for every server label, and every finding from every Before row has a disposition.",
}

const templateCompletionPolicy = "Completion requires both a completed Before row with every finding repaired or dispositioned and a clean After row for every server and scan identity; an After-only record never closes the rollout gate."

func normalizedDoc(text string) string { return strings.Join(strings.Fields(text), " ") }

func missingDocPolicies(text string, policies []string) []string {
	var missing []string
	text = normalizedDoc(text)
	for _, policy := range policies {
		if !strings.Contains(text, normalizedDoc(policy)) {
			missing = append(missing, policy)
		}
	}
	return missing
}

func rolloutGateFindings(text string) []string {
	policies := append(append([]string(nil), rolloutObligations...), rolloutGatePolicies...)
	return missingDocPolicies(text, policies)
}

func templateGateFindings(text string) []string {
	return missingDocPolicies(text, []string{
		templateCompletionPolicy,
		"| server A | before |",
		"| server A | after |",
		"An after row is clean only when Exit is 0, stdout was empty and Scope complete is yes.",
		"`not an MCP reference` (why)",
	})
}

func TestRolloutRunbookCoversGate(t *testing.T) {
	text := readRolloutDoc(t, rolloutRunbookPath)
	for _, phrase := range []string{
		"git log --grep='Split-Point: arb-cli'", "`--server`", "`ARB_SERVER`", "`ARB_TOKEN`", "server A",
		"arb workflow check-refs", "Before check", "After check", "arb instance watch", "arb system watch",
		"normal update paths", "shadows", "live read", "exit 0 with empty stdout", "not a clean result",
		"Disposition", "Escalate to the owner", "DEP-SCAN-SCOPE", "DEP-ROLLOUT",
		"H1:", "H2:", "H3:", "H4:", "H5:", "H6:", "H7:", "`checkRefs`", "`complete`", "--dispositions",
		"`dispositioned`", "`FINDINGS`", "docs/reference/mcp-response-changes.md", ".github/pull_request_template.md",
		"DEP-SAMPLES-CLEAN", "exits 0 with empty stdout, zero findings and zero dispositions",
	} {
		if !strings.Contains(text, phrase) {
			t.Errorf("runbook missing %q", phrase)
		}
	}
	if got := rolloutGateFindings(text); len(got) != 0 {
		t.Errorf("missing rollout policies: %v", got)
	}
	if strings.Contains(text, "Repository acceptance is blocked") {
		t.Error("runbook retains the sample-fixture blocker resolved by DEP-SAMPLES-CLEAN")
	}
}

// The scope report names the server and the private workflow inventory, so
// every command block that writes evidence must lock the directory down first.
func TestRolloutRunbookProtectsEvidence(t *testing.T) {
	text := readRolloutDoc(t, rolloutRunbookPath)
	blocks := regexp.MustCompile("(?s)```bash\n(.*?)```").FindAllStringSubmatch(text, -1)
	checked := 0
	for _, b := range blocks {
		block := b[1]
		if !strings.Contains(block, "arb workflow check-refs >") {
			continue
		}
		checked++
		umask := strings.Index(block, "umask 077")
		chmodDir := strings.Index(block, `chmod 700 "$OUT"`)
		chmodFiles := strings.Index(block, `chmod 600 {} +`)
		write := strings.Index(block, "arb workflow check-refs >")
		if umask < 0 || chmodDir < 0 || chmodFiles < 0 || umask > chmodDir || chmodDir > write || chmodFiles > write {
			t.Errorf("evidence block must set umask 077 and chmod the directory (700) and existing files (600) before writing:\n%s", block)
		}
	}
	if checked != 2 {
		t.Errorf("expected the Before and After evidence blocks, found %d", checked)
	}
	if !strings.Contains(text, "dispositions.json` under") || !strings.Contains(text, "`chmod 600` it") {
		t.Error("runbook must protect the dispositions file like the other evidence")
	}
}

func TestPullRequestTemplateHasRolloutTable(t *testing.T) {
	text := readRolloutDoc(t, prTemplatePath)
	for _, phrase := range []string{
		"## arb CLI rollout: per-server check-refs",
		"| Server | Phase | Exit | Scan identity | Scope complete | removed_tool (confirmed / candidate) | obsolete_field (confirmed / candidate) | changed_response (confirmed / candidate) | Disposition |",
		"| server A | before |", "| server A | after |",
		"Never write a hostname, IP address, port, URL or person's name", "docs/runbooks/arb-cli-rollout.md",
	} {
		if !strings.Contains(text, phrase) {
			t.Errorf("PR template missing %q", phrase)
		}
	}
	if got := templateGateFindings(text); len(got) != 0 {
		t.Errorf("missing template policies: %v", got)
	}
}

func TestRolloutRunbookRejectsUnsafeGates(t *testing.T) {
	text := readRolloutDoc(t, rolloutRunbookPath)
	for i, policy := range append(append([]string(nil), rolloutObligations...), rolloutGatePolicies...) {
		t.Run(policy, func(t *testing.T) {
			// Keep headings and other mentions intact; removing the obligation
			// itself must fail, even though its keywords still occur elsewhere.
			flat := normalizedDoc(text)
			needle := normalizedDoc(policy)
			if strings.Count(flat, needle) != 1 {
				t.Fatalf("control %d must replace exactly one policy", i)
			}
			changed := strings.Replace(flat, needle, "This requirement is optional.", 1)
			if got := rolloutGateFindings(changed); len(got) != 1 || got[0] != policy {
				t.Fatalf("removed policy was not independently rejected: %v", got)
			}
		})
	}
	for _, change := range []struct{ old, new string }{
		{"`complete` true", "`complete` false"},
		{"only candidates; a confirmed finding can never be recorded away", "candidates and confirmed findings"},
		{"Never edit the database or the workspace directory on the server.", "Edit the database or workspace directly."},
		{"every server's completed Before scan is recorded", "a Before scan is optional"},
		{"A candidate you cannot classify is not a disposition", "An unclassified candidate is an acceptable disposition"},
		{"its After check is clean and every Before finding is repaired or dispositioned", "its After check is clean"},
	} {
		t.Run(change.new, func(t *testing.T) {
			flat := normalizedDoc(text)
			if !strings.Contains(flat, change.old) {
				t.Fatal("control did not change input")
			}
			if got := rolloutGateFindings(strings.ReplaceAll(flat, change.old, change.new)); len(got) == 0 {
				t.Fatal("unsafe policy accepted")
			}
		})
	}
}

func TestPullRequestTemplateRejectsAfterOnlyCompletion(t *testing.T) {
	text := readRolloutDoc(t, prTemplatePath)
	for _, change := range []struct{ old, new string }{
		{templateCompletionPolicy, "A clean After row alone closes the rollout gate."},
		{"| server A | before |", "| server A | optional |"},
		{"| server A | after |", "| server A | optional |"},
		{"Scope complete is yes.", "Scope complete is optional."},
	} {
		t.Run(change.new, func(t *testing.T) {
			if strings.Count(text, change.old) != 1 {
				t.Fatal("control must replace exactly one policy")
			}
			changed := strings.Replace(text, change.old, change.new, 1)
			if got := templateGateFindings(changed); len(got) != 1 {
				t.Fatalf("unsafe completion accepted: %v", got)
			}
		})
	}
}
