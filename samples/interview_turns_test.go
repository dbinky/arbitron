package samples_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/domain/workflow"
)

// Interview nodes must never let a turn end on a status line. A rule that
// counted "read some files" as the turn's one action made GPT interviewers read,
// announce what they read, and stop, so the human had to type "continue". Every
// interactive node's prompt says a turn ends only with something the human can
// answer, and no prompt makes reading files a turn of its own.
func TestInterviewPromptsNeverEndATurnOnAStatusLine(t *testing.T) {
	const want = "Every turn ends with something the human can answer"
	readIsATurn := regexp.MustCompile(`(?i)\bOR\s+read\s+(one or two|some|a few)?\s*files?\b[^.]*\bthen\s+STOP`)

	seen := 0
	for _, sample := range []string{"spec", "design", "ideate", "plan", "legacy-feature-pipeline"} {
		wf := loadSample(t, sample)
		for _, n := range wf.Nodes {
			if n.Type != "interactive_agent" && n.Type != "interactive_llm" {
				continue
			}
			seen++
			t.Run(sample+"/"+n.ID, func(t *testing.T) {
				var prompt strings.Builder
				for _, f := range []string{n.Config.OrchestrationFile, n.Config.TemplateFile} {
					if f == "" {
						continue
					}
					b, err := os.ReadFile(filepath.Join(sample, f))
					if err != nil {
						t.Fatalf("read %s: %v", f, err)
					}
					prompt.Write(b)
					prompt.WriteString("\n")
				}
				p := prompt.String()
				if !strings.Contains(p, want) {
					t.Errorf("prompt lacks the turn-ending rule %q", want)
				}
				if m := readIsATurn.FindString(p); m != "" {
					t.Errorf("prompt makes reading files a turn of its own: %q", m)
				}
			})
		}
	}
	if seen == 0 {
		t.Fatal("found no interactive nodes; the sample list is stale")
	}
}

// Both spec interviews run on the bundled interviewer role: whole-spec
// approval, commit-only and answerable turns, with the push left to the
// downstream checkpoint script.
func TestBundledSpecInterviewUsesDefaultRole(t *testing.T) {
	for _, c := range []struct {
		sample string
		path   []string
		fields []string
	}{
		{"spec", []string{"brainstorm-spec", "checkpoint-push-spec"}, []string{"spec_path"}},
		{"legacy-feature-pipeline", []string{"brainstorm-spec", "repromote-slug", "checkpoint-push-spec"}, []string{"slug", "spec_path"}},
	} {
		t.Run(c.sample, func(t *testing.T) {
			wf := loadSample(t, c.sample)
			n := nodeByID(wf, "brainstorm-spec")
			if n.Type != workflow.NodeTypeInteractiveAgent || n.Config.ModelProfile != "interviewer" {
				t.Errorf("brainstorm-spec = %s on %q, want interactive_agent on interviewer", n.Type, n.Config.ModelProfile)
			}
			for _, f := range []string{n.Config.OrchestrationFile, n.Config.TemplateFile} {
				raw, err := os.ReadFile(filepath.Join(c.sample, f))
				if err != nil {
					t.Fatal(err)
				}
				p := strings.ToLower(string(raw))
				for _, want := range []string{"approv", "whole spec", "commit", "never push"} {
					if !strings.Contains(p, want) {
						t.Errorf("%s lacks %q", f, want)
					}
				}
				for _, gone := range []string{"git -c ./work push", "push --quiet", "network egress", "sandbox with"} {
					if strings.Contains(p, gone) {
						t.Errorf("%s still says %q", f, gone)
					}
				}
			}
			orch, err := os.ReadFile(filepath.Join(c.sample, n.Config.OrchestrationFile))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(orch), "Every turn ends with something the human can answer") {
				t.Error("orchestration lacks the answerable-turn rule")
			}
			for i := 0; i+1 < len(c.path); i++ {
				if !hasEdge(wf, c.path[i], c.path[i+1]) {
					t.Errorf("missing edge %s -> %s", c.path[i], c.path[i+1])
				}
			}
			push := nodeByID(wf, "checkpoint-push-spec")
			if push.Type != workflow.NodeTypeScript || !strings.HasSuffix(push.Config.ScriptFile, "checkpoint-push.sh") {
				t.Errorf("checkpoint-push-spec = %s %q, want the push script", push.Type, push.Config.ScriptFile)
			}
			if strings.Contains(strings.ToLower(push.Description), "codex") {
				t.Errorf("checkpoint-push-spec description still names codex: %q", push.Description)
			}
			var required []string
			raw, err := json.Marshal(n.Config.OutputSchema)
			if err != nil {
				t.Fatal(err)
			}
			var schema struct {
				Required []string `json:"required"`
			}
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			required = schema.Required
			if !slices.Equal(required, c.fields) {
				t.Errorf("result fields = %q, want %q", required, c.fields)
			}
		})
	}
}
