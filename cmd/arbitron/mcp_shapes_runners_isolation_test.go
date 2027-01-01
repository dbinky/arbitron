package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/runner"
)

// Isolation proofs for the runner parity fixtures: nothing outside the case
// may change a compared payload between its REST and MCP halves, and no
// executable the host names may stand in for the fixtures' stubs.

// EDGE — a settled runner stack records no further built-in telemetry, so a
// sample cannot land between the REST and MCP halves of a case; the compared
// payload still carries the built-in runner's (fixed) telemetry.
func TestRnrBootStack_TelemetryHoldsStillAcrossTheComparison(t *testing.T) {
	ds := rnrBootStack(t)
	rnrSettleBuiltin(t, ds)
	ctx := adminCtxForLocalUser(t, ds)

	rest := restValue(t, shapeRouter(ds), ctx, admCall(http.MethodGet, "/runners/builtin", nil)(nil))
	before := ds.remote.Hub.Window(runner.BuiltInRunnerID)
	// The production sampler records again every interval; wait past two.
	require.Never(t, func() bool {
		return !reflect.DeepEqual(before, ds.remote.Hub.Window(runner.BuiltInRunnerID))
	}, 2*ds.remote.Telemetry.Every()+time.Second, 100*time.Millisecond,
		"no built-in telemetry sample may arrive once the case is settled")
	mcp := mcpValue(t, newMCPServer(ds), ctx, "runner_get", map[string]any{"id": string(runner.BuiltInRunnerID)})

	requireSameJSON(t, rest, mcp, "runner_get/builtin across a telemetry interval")
	body := admBody(t, mcp)
	tel := admBody(t, body["telemetry"])
	require.Equal(t, json.Number("4"), tel["cores"], "the payload carries the fixture's sample")
	require.Len(t, body["recentTelemetry"], 1, "exactly the fixture's one sample")
}

// rnrDecoy writes an executable that records each launch in a marker file,
// standing in for a host harness named by ARBITRON_LLM_BINARYPATH.
func rnrDecoy(t *testing.T) (bin, marker string) {
	t.Helper()
	dir := t.TempDir()
	bin, marker = filepath.Join(dir, "host-claude"), filepath.Join(dir, "launched")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\" >> '"+marker+"'\nexit 1\n"), 0o700))
	return bin, marker
}

// ERROR — an inherited ARBITRON_LLM_BINARYPATH never reaches a runner parity
// stack: the stub harness answers every probe.
func TestRnrBootStack_InheritedBinaryOverrideNeverRuns(t *testing.T) {
	bin, marker := rnrDecoy(t)
	t.Setenv("ARBITRON_LLM_BINARYPATH", bin)
	ds := rnrBootStack(t)
	rnrSettleBuiltin(t, ds)
	require.NoFileExists(t, marker, "the host's binary override must not run in a parity fixture")
}

// ERROR — an inherited ARBITRON_LLM_BINARYPATH never outranks the lifecycle
// root's claude stub.
func TestLifecycleClaudeStub_InheritedBinaryOverrideNeverRuns(t *testing.T) {
	bin, marker := rnrDecoy(t)
	t.Setenv("ARBITRON_LLM_BINARYPATH", bin)
	leaf := &lifecycleHTTP{source: []string{rootOld}}
	ds, _, _ := buildLifecycleRoot(t, lifecycleClaudeStub(t)+"profiles: []\n", leaf)
	ctx := lifecycleConnection(t, ds)
	require.NoError(t, ds.Start(ctx))
	ds.startReadyWorkers(ds.lifecycleContext())
	rnrAwaitProbePass(t, ds)
	require.NoFileExists(t, marker, "the host's binary override must not run in a lifecycle root")
}
