package main

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/claudecli"
	configadapter "github.com/arbitron/arbitron/adapter/config"
	providersadapter "github.com/arbitron/arbitron/adapter/provider"
	"github.com/arbitron/arbitron/adapter/runneragent/config"
	"github.com/arbitron/arbitron/adapter/runneragent/executor"
	"github.com/arbitron/arbitron/adapter/runneragent/transfer"
	"github.com/arbitron/arbitron/adapter/runneragent/workspace"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runneragent"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sessionInputs(t *testing.T, codexOn bool) sessionExecInputs {
	t.Helper()
	root := t.TempDir()
	factory := providersadapter.NewFactory(providersadapter.Deps{
		ClaudeChatConfig: claudecli.Config{BinaryPath: "/bin/false", WorkspaceRoot: root}, HTTPClient: http.DefaultClient,
	})
	cfg := config.Config{ConfigDir: root, ServerURL: "http://127.0.0.1", WorkspaceRoot: filepath.Join(root, "workspaces")}
	rules, err := configadapter.LoadCapabilityRules(filepath.Join(root, "capabilities.yaml"))
	require.NoError(t, err)
	xfer := transfer.NewClient(cfg.ServerURL, "local-key", http.DefaultClient, nil)
	_, syncer, err := buildWorkspaceJobs(cfg, cfg.WorkspaceRoot, xfer, claudecli.NewExecRunner(), "/bin/false", rules)
	require.NoError(t, err)
	return sessionExecInputs{
		Factory: factory, AgentConfig: claudecli.Config{BinaryPath: "/bin/false", WorkspaceRoot: cfg.WorkspaceRoot},
		CodexBinary: "/bin/false", CodexInteractive: codexOn,
		HarnessVersions: func() map[string]string { return map[string]string{"claude": "2.1.400", "codex": "0.135.0"} },
		Syncer:          syncer, Transfer: xfer,
	}
}

func TestNewSessionExec_LinksPortabilityStreamsAndTransfer(t *testing.T) {
	in := sessionInputs(t, false)
	se, err := newSessionExec(in)
	require.NoError(t, err)
	for _, backend := range []string{workflow.BackendClaudeCode, workflow.BackendCodex} {
		_, ok := se.Sessions.For(backend)
		assert.True(t, ok, backend)
	}
	p, err := se.Streams.StreamProviderFor(provider.ResolvedBinding{Kind: provider.ProfileKindAgent, Backend: workflow.BackendClaudeCode, Model: "claude-sonnet-4-5"})
	require.NoError(t, err)
	assert.NotNil(t, p)
	_, err = se.Streams.StreamProviderFor(provider.ResolvedBinding{Kind: provider.ProfileKindAgent, Backend: workflow.BackendCodex, Model: "gpt-6.1-sol"})
	assert.Error(t, err, "codex interactive stays off without the operator opt-in")
	exec, err := executor.New(in.Factory, executor.Config{ScratchRoot: t.TempDir(), Streams: se.Streams, Sessions: se.Sessions, Syncer: se.Syncer, Transfer: se.Transfer})
	require.NoError(t, err)
	ok, reason := exec.Supports(runneragent.Dispatch{Op: runneragent.OpSessionImport, Session: &runneragent.SessionJob{
		Backend: workflow.BackendClaudeCode, WorkDir: "/srv/workspaces/r1", TransferToken: "session-token", Bundle: &runneragent.SessionBundleMeta{Backend: workflow.BackendClaudeCode},
	}})
	assert.True(t, ok, reason)
	ok, reason = exec.Supports(runneragent.Dispatch{Op: runneragent.OpStream, Chat: &runneragent.ChatJob{
		Model: "claude-sonnet-4-5", Prompt: "continue", Stream: true, CredentialKind: "anthropic_subscription",
		Backend: workflow.BackendClaudeCode, WorkDir: "/srv/workspaces/r1", ProfileKind: "agent", NativeCheckpoint: true, SessionExportToken: "parent-token",
	}})
	assert.True(t, ok, reason)
	in.CodexInteractive = true
	se, err = newSessionExec(in)
	require.NoError(t, err)
	p, err = se.Streams.StreamProviderFor(provider.ResolvedBinding{Kind: provider.ProfileKindAgent, Backend: workflow.BackendCodex, Model: "gpt-6.1-sol"})
	require.NoError(t, err)
	assert.NotNil(t, p)
}

func TestNewSessionExec_RequiresItsDeps(t *testing.T) {
	for name, clear := range map[string]func(*sessionExecInputs){
		"Factory":            func(in *sessionExecInputs) { in.Factory = nil },
		"HarnessVersions":    func(in *sessionExecInputs) { in.HarnessVersions = nil },
		"Syncer":             func(in *sessionExecInputs) { in.Syncer = nil },
		"typed-nil Syncer":   func(in *sessionExecInputs) { in.Syncer = (*workspace.Syncer)(nil) },
		"Transfer":           func(in *sessionExecInputs) { in.Transfer = nil },
		"typed-nil Transfer": func(in *sessionExecInputs) { in.Transfer = (*transfer.Client)(nil) },
	} {
		t.Run(name, func(t *testing.T) {
			in := sessionInputs(t, false)
			clear(&in)
			_, err := newSessionExec(in)
			require.Error(t, err)
			assert.Contains(t, err.Error(), strings.TrimPrefix(name, "typed-nil "))
		})
	}
}
