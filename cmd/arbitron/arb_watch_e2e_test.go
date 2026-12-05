package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

const arbWatchOKManifest = `{
  "name": "arb-watch-ok",
  "description": "holds briefly, then succeeds",
  "inputs": [],
  "nodes": [
    {"id": "hold", "type": "tool_call", "entrypoint": true,
     "config": {"command": "sh", "args": ["-c", "sleep 1; echo '{}'"]}},
    {"id": "done", "type": "transform",
     "config": {"operations": [{"variable": "ok", "operation": "set", "value": true}]}}
  ],
  "edges": [{"source": "hold", "target": "done"}]
}`

const arbWatchFailManifest = `{
  "name": "arb-watch-fail",
  "description": "holds briefly, then fails",
  "inputs": [],
  "nodes": [
    {"id": "boom", "type": "tool_call", "entrypoint": true, "errorBehavior": {"type": "halt"},
     "config": {"command": "sh", "args": ["-c", "sleep 1; exit 3"]}}
  ],
  "edges": []
}`

const arbWatchHoldManifest = `{
  "name": "arb-watch-hold",
  "description": "runs until cancelled",
  "inputs": [],
  "nodes": [
    {"id": "hold", "type": "tool_call", "entrypoint": true,
     "config": {"command": "sh", "args": ["-c", "sleep 30; echo '{}'"]}}
  ],
  "edges": []
}`

// arbWatchQuickManifest completes at once; system-watch tests trigger it repeatedly.
const arbWatchQuickManifest = `{
  "name": "arb-watch-quick",
  "description": "completes immediately",
  "inputs": [],
  "nodes": [
    {"id": "set", "type": "transform", "entrypoint": true,
     "config": {"operations": [{"variable": "ok", "operation": "set", "value": true}]}}
  ],
  "edges": []
}`

// bootWatchStack boots the REAL started composition root with the given
// private workflows and serves exactly NewRouterFromDeps(ds.httpDeps()).
func bootWatchStack(t *testing.T, workflows map[string]string) (*domainStack, *httptest.Server) {
	t.Helper()
	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	for name, manifest := range workflows {
		writeWorkflow(t, workspaceDir, name, manifest)
	}
	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspaceDir) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n"
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	ds, err := initStartedDomain(context.Background(), configPath)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	t.Cleanup(srv.Close)
	return ds, srv
}

// arbNDJSON decodes every non-empty stdout line as one JSON object.
func arbNDJSON(t *testing.T, out string) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(l), &m), "not an NDJSON line: %q", l)
		lines = append(lines, m)
	}
	return lines
}

// arbStderrCode returns error.code from the last stderr error envelope.
func arbStderrCode(t *testing.T, stderr string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var env struct {
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(lines[i]), &env) == nil && env.Error != nil {
			return env.Error.Code
		}
	}
	t.Fatalf("no error envelope on stderr: %q", stderr)
	return ""
}

// arbFinalState reads the outcome a watch printed last: a server terminal
// event or the arb.state snapshot.
func arbFinalState(t *testing.T, last map[string]any) string {
	t.Helper()
	switch last["type"] {
	case "arb.state":
		return last["data"].(map[string]any)["state"].(string)
	case engine.EventTypeInstanceCompleted:
		return "completed"
	case engine.EventTypeInstanceFailed:
		return "failed"
	case engine.EventTypeInstanceCancelled:
		return "cancelled"
	}
	t.Fatalf("last line is not a terminal outcome: %v", last)
	return ""
}

func TestArbInstanceWatchE2E_CompletedRunStreamsEventsAndExits0(t *testing.T) {
	ds, srv := bootWatchStack(t, map[string]string{"arb-watch-ok": arbWatchOKManifest})
	id, _, err := ds.eng.Trigger(context.Background(), "arb-watch-ok", map[string]any{}, "normal")
	require.NoError(t, err)

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "watch", id.String(), "--timeout", "60s")

	require.Equal(t, 0, code, "stderr: %s", stderr)
	lines := arbNDJSON(t, stdout)
	require.NotEmpty(t, lines)
	sawNode := false
	for _, l := range lines {
		if typ, _ := l["type"].(string); strings.HasPrefix(typ, "node.") {
			sawNode = true
		}
	}
	assert.True(t, sawNode, "live node events from the real bus are printed: %s", stdout)
	assert.Equal(t, "completed", arbFinalState(t, lines[len(lines)-1]))
	saved, err := ds.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateCompleted, saved.State)
}

func TestArbInstanceWatchE2E_FailedRunExits7(t *testing.T) {
	ds, srv := bootWatchStack(t, map[string]string{"arb-watch-fail": arbWatchFailManifest})
	id, _, err := ds.eng.Trigger(context.Background(), "arb-watch-fail", map[string]any{}, "normal")
	require.NoError(t, err)

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "watch", id.String(), "--timeout", "60s")

	require.Equal(t, 7, code, "stderr: %s", stderr)
	assert.Equal(t, "RUN_FAILED", arbStderrCode(t, stderr))
	lines := arbNDJSON(t, stdout)
	require.NotEmpty(t, lines)
	assert.Equal(t, "failed", arbFinalState(t, lines[len(lines)-1]))
}

func TestArbInstanceWatchE2E_CancelledRunExits7(t *testing.T) {
	ds, srv := bootWatchStack(t, map[string]string{"arb-watch-hold": arbWatchHoldManifest})
	id, _, err := ds.eng.Trigger(context.Background(), "arb-watch-hold", map[string]any{}, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		inst, e := ds.instanceRepo.Get(context.Background(), id)
		return e == nil && inst.State == instance.StateRunning
	}, 20*time.Second, 50*time.Millisecond)

	type result struct {
		stdout, stderr string
		code           int
	}
	done := make(chan result, 1)
	go func() {
		o, e, c := runArb(t, srv.URL, "", nil, "instance", "watch", id.String(), "--timeout", "60s")
		done <- result{o, e, c}
	}()
	time.Sleep(300 * time.Millisecond) // either path (live event or snapshot) must end in 7
	resp, err := http.Post(srv.URL+"/api/v1/instances/"+id.String()+"/cancel", "application/json", nil)
	require.NoError(t, err)
	resp.Body.Close()
	require.Less(t, resp.StatusCode, 300)

	select {
	case r := <-done:
		require.Equal(t, 7, r.code, "stderr: %s", r.stderr)
		lines := arbNDJSON(t, r.stdout)
		require.NotEmpty(t, lines)
		assert.Equal(t, "cancelled", arbFinalState(t, lines[len(lines)-1]))
	case <-time.After(60 * time.Second):
		t.Fatal("watch did not end after the run was cancelled")
	}
}

func TestArbInstanceWatchE2E_AlreadyFinishedRunPrintsOneStateLine(t *testing.T) {
	ds, srv := bootWatchStack(t, nil)
	for _, tc := range []struct {
		state instance.State
		code  int
	}{{instance.StateCompleted, 0}, {instance.StateFailed, 7}, {instance.StateCancelled, 7}} {
		id := ssSeed(t, ds, nil, tc.state)

		stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "watch", id.String())

		require.Equal(t, tc.code, code, "state %s stderr: %s", tc.state, stderr)
		lines := arbNDJSON(t, stdout)
		require.Len(t, lines, 1, "state %s: exactly one line", tc.state)
		assert.Equal(t, "arb.state", lines[0]["type"])
		data := lines[0]["data"].(map[string]any)
		assert.Equal(t, string(tc.state), data["state"])
		assert.Equal(t, id.String(), data["id"])
	}
}

func TestArbInstanceWatchE2E_UnknownInstanceExits3(t *testing.T) {
	_, srv := bootWatchStack(t, nil)

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "watch", uuid.New().String())

	require.Equal(t, 3, code, "stderr: %s", stderr)
	assert.Empty(t, stdout)
	assert.Equal(t, "NOT_FOUND", arbStderrCode(t, stderr), "the pre-upgrade 404 is classified by status")
}

func TestArbInstanceWatchE2E_TimeoutExits8(t *testing.T) {
	ds, srv := bootWatchStack(t, nil)
	id := ssSeed(t, ds, nil, instance.StateRunning) // a row with no execution: never terminal

	_, stderr, code := runArb(t, srv.URL, "", nil, "instance", "watch", id.String(), "--timeout", "300ms")

	require.Equal(t, 8, code, "stderr: %s", stderr)
	assert.Equal(t, "TIMEOUT", arbStderrCode(t, stderr))
}

func TestArbInstanceWatchE2E_SubtreeEndsWhenTheWatchedParentFinishes(t *testing.T) {
	ds := bootGraphStateStack(t)
	srv := gsServeAPI(t, ds)
	parentID, _, err := ds.eng.Trigger(context.Background(), "gs-fanout", map[string]any{}, "normal")
	require.NoError(t, err)

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "watch", parentID.String(), "--subtree", "--timeout", "60s")

	require.Equal(t, 0, code, "stderr: %s", stderr)
	lines := arbNDJSON(t, stdout)
	require.NotEmpty(t, lines)
	childTerminal := -1
	for i, l := range lines {
		src, _ := l["sourceInstanceId"].(string)
		if src != "" && src != parentID.String() && l["type"] == engine.EventTypeInstanceCompleted {
			childTerminal = i
			break
		}
	}
	require.GreaterOrEqual(t, childTerminal, 0, "--subtree prints descendant events with their sourceInstanceId")
	require.Less(t, childTerminal, len(lines)-1, "a child's terminal event never ends the watch")
	last := lines[len(lines)-1]
	assert.Equal(t, "completed", arbFinalState(t, last))
	if last["type"] == engine.EventTypeInstanceCompleted {
		assert.Equal(t, parentID.String(), last["sourceInstanceId"], "only the watched root's own end finishes the watch")
	}
	assert.NotEqual(t, adapthttp.SubtreeInactiveEventType, last["type"])
}
