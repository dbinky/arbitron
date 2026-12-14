package samples_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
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
