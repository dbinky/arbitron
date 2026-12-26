package samples_test

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// runSampleScript runs a shipped script with in as its stdin JSON.
func runSampleScript(t *testing.T, path string, in map[string]any) (stdout, stderr string, err error) {
	t.Helper()
	raw, marshalErr := json.Marshal(in)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	var out, errOut strings.Builder
	cmd := exec.Command("/bin/sh", path)
	cmd.Stdin = strings.NewReader(string(raw))
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.String(), errOut.String(), err
}

// commit-review offers one branch per family, each on a bundled role, and
// refuses every retired choice.
func TestCommitReviewBundledChoices(t *testing.T) {
	wf := loadSample(t, "commit-review")
	def := ""
	for _, in := range wf.Inputs {
		if in.Name == "reviewer" {
			def, _ = in.Default.(string)
		}
	}
	if def != "judge" {
		t.Errorf("reviewer default = %q, want judge", def)
	}

	for _, c := range []struct{ choice, node, role string }{
		{def, "review-gpt-sol", "judge"},
		{"judge", "review-gpt-sol", "judge"},
		{"reviewer", "review-opus", "reviewer"},
	} {
		port := route(t, wf, "route", nil, map[string]any{"reviewer": c.choice})
		target := edgeTarget(wf, "route", port)
		if target != c.node {
			t.Errorf("reviewer=%q routed to %q, want %q", c.choice, target, c.node)
			continue
		}
		if got := nodeByID(wf, target).Config.ModelProfile; got != c.role {
			t.Errorf("%s model_profile = %q, want %q", target, got, c.role)
		}
		if !hasEdge(wf, target, "collect") {
			t.Errorf("%s does not go to collect", target)
		}
	}

	agents := 0
	for _, n := range wf.Nodes {
		if n.Config.ModelProfile != "" {
			agents++
		}
	}
	if agents != 2 {
		t.Errorf("review branches = %d, want 2", agents)
	}

	for _, old := range []string{"gpt-sol", "opus", "sonnet", "glm", "deepseek"} {
		port := route(t, wf, "route", nil, map[string]any{"reviewer": old})
		if got := edgeTarget(wf, "route", port); got != "unknown-reviewer" {
			t.Errorf("reviewer=%q routed to %q, want unknown-reviewer", old, got)
		}
		_, stderr, err := runSampleScript(t, "commit-review/"+nodeByID(wf, "unknown-reviewer").Config.ScriptFile, map[string]any{"reviewer": old})
		if err == nil {
			t.Errorf("rejection of %q exited 0", old)
		}
		want := "commit-review: unknown reviewer '" + old + "'; use one of: judge, reviewer\n"
		if stderr != want {
			t.Errorf("rejection stderr = %q, want %q", stderr, want)
		}
	}

	for _, c := range []struct{ node, reviewer string }{{"review-gpt-sol", "judge"}, {"review-opus", "reviewer"}} {
		stdout, stderr, err := runSampleScript(t, "commit-review/"+nodeByID(wf, "collect").Config.ScriptFile, map[string]any{
			"reviewer": c.reviewer,
			c.node:     map[string]any{"response": "Findings.\nVERDICT: request-changes"},
		})
		if err != nil {
			t.Fatalf("collect: %v: %s", err, stderr)
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatalf("collect output %q: %v", stdout, err)
		}
		want := map[string]string{"review": "Findings.\nVERDICT: request-changes", "reviewer": c.reviewer, "node": c.node, "verdict": "request-changes"}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s collect.%s = %q, want %q", c.node, k, got[k], v)
			}
		}
	}
}

// Near-misses of the two choices are refused rather than matched loosely, and
// the refusal reports them as data, never running them.
func TestCommitReviewRefusesNearMissChoices(t *testing.T) {
	wf := loadSample(t, "commit-review")
	script := "commit-review/" + nodeByID(wf, "unknown-reviewer").Config.ScriptFile
	for _, bad := range []string{"", "Judge", "REVIEWER", " judge", "judge ", "judge,reviewer", "second-judge", "$(exit 0)"} {
		port := route(t, wf, "route", nil, map[string]any{"reviewer": bad})
		if got := edgeTarget(wf, "route", port); got != "unknown-reviewer" {
			t.Errorf("reviewer=%q routed to %q, want unknown-reviewer", bad, got)
		}
		_, stderr, err := runSampleScript(t, script, map[string]any{"reviewer": bad})
		want := "commit-review: unknown reviewer '" + bad + "'; use one of: judge, reviewer\n"
		if err == nil || stderr != want {
			t.Errorf("reviewer=%q: err=%v stderr=%q, want failure with %q", bad, err, stderr, want)
		}
	}
}

// collect fails closed when the chosen branch gave no usable review, and says
// "unknown" when the review carries no verdict line.
func TestCommitReviewCollectUnhappyPaths(t *testing.T) {
	wf := loadSample(t, "commit-review")
	script := "commit-review/" + nodeByID(wf, "collect").Config.ScriptFile
	ok := map[string]any{"response": "VERDICT: approve"}
	for name, in := range map[string]map[string]any{
		"no branch ran":       {"reviewer": "judge"},
		"empty response":      {"review-gpt-sol": map[string]any{"response": ""}},
		"missing response":    {"review-opus": map[string]any{"error": "synthetic failure"}},
		"non-string response": {"review-opus": map[string]any{"response": 7}},
		"both branches ran":   {"review-gpt-sol": ok, "review-opus": ok},
	} {
		stdout, stderr, err := runSampleScript(t, script, in)
		if err == nil || stdout != "" || !strings.Contains(stderr, "expected exactly one completed review-* node") {
			t.Errorf("%s: err=%v stdout=%q stderr=%q, want a refusal", name, err, stdout, stderr)
		}
	}

	stdout, stderr, err := runSampleScript(t, script, map[string]any{"review-opus": map[string]any{"response": "No verdict here."}})
	if err != nil || !strings.Contains(stdout, `"verdict":"unknown"`) {
		t.Errorf("no verdict line: err=%v stdout=%q stderr=%q, want verdict unknown", err, stdout, stderr)
	}
}
