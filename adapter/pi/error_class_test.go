package pi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/domain/provider"
)

func TestRunAgent_PinnedTurnFailureNamesErrorClass(t *testing.T) {
	binding := piBinding("anthropic/uncatalogued-model", provider.EffortDefault)
	binding.Pinned = true
	prefix := fmt.Sprintf("pi: turn failed (model %q): ", binding.Model)

	for _, tc := range []struct {
		name       string
		stopReason string
		message    string
		want       string
	}{
		{"rate_limit", "error", "429 Too Many Requests sk-canary-1", "class rate_limit http 429"},
		{"context_length", "error", "prompt is too long: 210000 tokens sk-canary-2", "class context_length"},
		{"upstream", "error", "502 Bad Gateway sk-canary-3", "class upstream http 502"},
		{"timeout", "error", "request timed out sk-canary-4", "class timeout"},
		{"unknown", "error", "weird failure 12345 sk-canary-5", "class unknown"},
		{"aborted", "aborted", "", "class aborted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &multiRunner{scripts: []runScript{compatibleProbe(), failedTurnScript(tc.stopReason, tc.message)}}
			m := mission()
			m.WorkDir = t.TempDir()
			_, err := newProvider(runner, binding).RunAgent(context.Background(), m)
			if !errors.Is(err, ErrTurnFailed) {
				t.Fatal("RunAgent must return an error wrapping ErrTurnFailed")
			}

			// Compare the whole error to catch any provider text, including the
			// canary, without printing that text if it leaks.
			if got, want := err.Error(), prefix+tc.want; got != want {
				t.Errorf("want %q, error includes a class field: %t", want, strings.HasPrefix(got, prefix+"class "))
			}
		})
	}
}

func TestRunAgent_OrdinaryTurnFailureKeepsMessage(t *testing.T) {
	const message = "400 You're out of extra usage."
	runner := &multiRunner{scripts: []runScript{compatibleProbe(), failedTurnScript("error", message)}}
	binding := piBinding("anthropic/claude-haiku-4-5", provider.EffortDefault)
	m := mission()
	m.WorkDir = t.TempDir()
	_, err := newProvider(runner, binding).RunAgent(context.Background(), m)
	if !errors.Is(err, ErrTurnFailed) {
		t.Fatal("RunAgent must return an error wrapping ErrTurnFailed")
	}
	if !strings.Contains(err.Error(), message) {
		t.Error("ordinary turn failure omitted the provider message")
	}
}

func failedTurnScript(stopReason, message string) runScript {
	var messageField string
	if message != "" {
		messageField = fmt.Sprintf(`,"errorMessage":%q`, message)
	}
	return runScript{lines: []string{
		sessionLine,
		fmt.Sprintf(`{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":%q%s}}`, stopReason, messageField),
	}}
}
