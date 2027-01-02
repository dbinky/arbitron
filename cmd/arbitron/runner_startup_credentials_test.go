package main

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRunnerStartupWithoutCredentialFixtures proves the keyless startup path:
// with no credential stores or connection rows and no inherited provider
// credentials, startup still launches nothing until readiness, then awards the
// complete keyless built-in source set and executes a credentialless step.
func TestRunnerStartupWithoutCredentialFixtures(t *testing.T) {
	t.Setenv("ARBITRON_MASTER_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	f := newStartupFixture(t, 60)
	// A credentialless script workflow executed through the routed process port.
	writeWorkflow(t, f.workspace, "startup-script", `{"name":"startup-script","inputs":[],"nodes":[
  {"id":"run","type":"script","entrypoint":true,"config":{"scriptFile":"scripts/emit.sh","interpreter":"/bin/sh","timeoutSeconds":30}}
],"edges":[]}`)
	scripts := filepath.Join(f.workspace, "users", localDefaultUser.String(), "startup-script", "scripts")
	require.NoError(t, os.MkdirAll(scripts, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(scripts, "emit.sh"), []byte("#!/bin/sh\nprintf '{\"ok\":true}\\n'\n"), 0o700))

	var fetches, providerCalls atomic.Int32
	runnerFake := newStartupCountedRunner("claude")
	ds, err := startMCPStack(context.Background(), f.configPath, f.deps(runnerFake, &fetches, &providerCalls))
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	assert.Zero(t, runnerFake.total(), "no harness launch at return")
	assert.Zero(t, fetches.Load())
	assert.Zero(t, providerCalls.Load())
	assert.False(t, ds.runners.registration.registered(), "registration is pending at return")
	var conns int
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM connections`).Scan(&conns))
	assert.Zero(t, conns)

	pipe := startStartupPipe(t, ds)
	pipe.initialize(2 * time.Second)
	pipe.initialized()
	<-runnerFake.entered
	runnerFake.Release()
	awaitStartupRegistration(t, ds, 10*time.Second)

	admin := adminCtxForLocalUser(t, ds)
	_, sources, err := ds.runners.registry.GetRunner(admin, runner.BuiltInRunnerID)
	require.NoError(t, err)
	byID := map[runner.SourceID]runner.Source{}
	for _, s := range sources {
		byID[s.ID] = s
	}
	assert.Contains(t, byID, rwAnthropic)
	assert.Contains(t, byID, runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredOpenAISubscription, ""))
	assert.Contains(t, byID, runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredNone, ""))
	for _, b := range []string{"pi", "opencode"} {
		s, ok := byID[runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredLocalHarness, b)]
		require.True(t, ok, "local harness source %s is always registered", b)
		assert.Equal(t, "harness_not_found", s.UnavailableReason)
	}

	id, _, err := ds.eng.Trigger(admin, "startup-script", map[string]any{}, "normal")
	require.NoError(t, err)
	done := waitTerminal(t, ds, id)
	assert.Equal(t, instance.StateCompleted, done.State)
	jobs := rwJobs(t, ds.db, id)
	require.Len(t, jobs, 1)
	assert.Equal(t, "process", jobs[0].Op)
	assert.Equal(t, "completed", jobs[0].State)
	assert.Equal(t, string(runner.BuiltInRunnerID), jobs[0].RunnerID)
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM connections`).Scan(&conns))
	assert.Zero(t, conns)
}
