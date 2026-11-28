package main

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/arbitron/arbitron/adapter/claudecli"
	"github.com/arbitron/arbitron/adapter/codex"
	providersadapter "github.com/arbitron/arbitron/adapter/provider"
	"github.com/arbitron/arbitron/adapter/runneragent/executor"
	"github.com/arbitron/arbitron/adapter/sessionports"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/arbitron/arbitron/domain/workflow"
)

// codexInteractiveEnv is the same operator opt-in used by the server.
const codexInteractiveEnv = "ARBITRON_CODEX_INTERACTIVE_VERIFIED"

type sessionExecInputs struct {
	Factory          *providersadapter.Factory
	AgentConfig      claudecli.Config
	Runner           claudecli.CommandRunner
	CodexBinary      string
	CodexInteractive bool
	Rules            provider.CapabilityRules
	MaxResponseBytes int64
	HarnessVersions  func() map[string]string
	Syncer           executor.SessionSyncer
	Transfer         executor.SessionTransfer
}

type sessionExec struct {
	Streams  engine.InteractiveStreamSelector
	Sessions *runner.SessionPortabilityRegistry
	Syncer   executor.SessionSyncer
	Transfer executor.SessionTransfer
}

func newSessionExec(in sessionExecInputs) (sessionExec, error) {
	var missing []string
	for _, dep := range []struct {
		name  string
		value any
	}{
		{"Factory", in.Factory}, {"HarnessVersions", in.HarnessVersions}, {"Syncer", in.Syncer}, {"Transfer", in.Transfer},
	} {
		if sessionDependencyMissing(dep.value) {
			missing = append(missing, dep.name)
		}
	}
	if len(missing) > 0 {
		return sessionExec{}, fmt.Errorf("arbitron-runner: sessions: missing %s", strings.Join(missing, ", "))
	}
	ports, err := sessionports.New(sessionports.MapVersion(in.HarnessVersions, "claude"), sessionports.MapVersion(in.HarnessVersions, "codex"))
	if err != nil {
		return sessionExec{}, fmt.Errorf("arbitron-runner: %w", err)
	}
	agentStreams := map[string]providersadapter.AgentStreamFactory{
		workflow.BackendClaudeCode: func(b provider.ResolvedBinding) engine.ChatProvider {
			return claudecli.NewStreamAgentAdapterForBinding(in.AgentConfig, b)
		},
	}
	if in.CodexInteractive {
		if strings.TrimSpace(in.CodexBinary) == "" {
			return sessionExec{}, errors.New("arbitron-runner: codex interactive is enabled but no codex binary was found")
		}
		agentStreams[workflow.BackendCodex] = func(b provider.ResolvedBinding) engine.ChatProvider {
			return codex.NewInteractiveProvider(codex.InteractiveConfig{Binding: b, Runner: in.Runner, BinaryPath: in.CodexBinary, CapabilityRules: in.Rules, MaxResponseBytes: in.MaxResponseBytes})
		}
	}
	return sessionExec{Streams: providersadapter.NewInteractiveStreamSelector(in.Factory, agentStreams, workflow.BackendClaudeCode), Sessions: ports, Syncer: in.Syncer, Transfer: in.Transfer}, nil
}

func sessionDependencyMissing(v any) bool {
	if v == nil {
		return true
	}
	switch rv := reflect.ValueOf(v); rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	}
	return false
}
