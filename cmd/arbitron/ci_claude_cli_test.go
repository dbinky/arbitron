package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// CI's test job installs the Claude Code CLI the dev tools image pins into a
// prefix of its own, and proves it runs before the gate starts.
func TestCIClaudeCLI_Wiring(t *testing.T) {
	dockerfile, err := os.ReadFile(filepath.Join("..", "..", "deploy", "dev", "Dockerfile"))
	require.NoError(t, err)
	pins := regexp.MustCompile(`(?m)^ARG CLAUDE_CODE_VERSION=(\S+)$`).FindAllStringSubmatch(string(dockerfile), -1)
	require.Len(t, pins, 1)
	pin := pins[0][1]

	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "layout.yml"))
	require.NoError(t, err)
	var wf struct {
		Jobs map[string]struct {
			Steps []map[string]any `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &wf))
	steps := wf.Jobs["test"].Steps

	install := "npm install -g --prefix \"$RUNNER_TEMP/claude-cli\" @anthropic-ai/claude-code@" + pin + "\n" +
		"echo \"$RUNNER_TEMP/claude-cli/bin\" >> \"$GITHUB_PATH\""
	var node, installs, checks, gates []int
	for i, st := range steps {
		uses, _ := st["uses"].(string)
		run, _ := st["run"].(string)
		if strings.HasPrefix(uses, "actions/setup-node@") {
			node = append(node, i)
		}
		switch strings.TrimSpace(run) {
		case install:
			installs = append(installs, i)
		case "sh scripts/ci/claude-cli-check.sh":
			checks = append(checks, i)
		case "make test-gate":
			gates = append(gates, i)
		}
		for _, key := range []string{"env", "with"} {
			m, _ := st[key].(map[string]any)
			for name := range m {
				for _, banned := range []string{"ANTHROPIC", "CLAUDE", "TOKEN"} {
					assert.NotContains(t, strings.ToUpper(name), banned, "step %d %s", i, key)
				}
			}
		}
	}
	require.Len(t, node, 1, "setup-node step")
	require.Len(t, installs, 1, "exactly one step installs the pinned CLI into the job's prefix")
	require.Len(t, checks, 1, "exactly one step runs the CLI check")
	require.Len(t, gates, 1, "make test-gate step")
	assert.Less(t, node[0], installs[0])
	assert.Less(t, installs[0], checks[0])
	assert.Less(t, checks[0], gates[0])

	for _, i := range []int{installs[0], checks[0]} {
		for _, key := range []string{"if", "continue-on-error", "working-directory"} {
			assert.NotContains(t, steps[i], key, "step %d", i)
		}
	}
	assert.NotContains(t, steps[gates[0]], "if")
	assert.NotContains(t, steps[gates[0]], "continue-on-error")
	assert.Equal(t, map[string]any{"EXPECT_CLI_PREFIX": "${{ runner.temp }}/claude-cli"}, steps[checks[0]]["env"])
}
